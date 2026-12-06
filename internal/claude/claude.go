package claude

import (
	"context"
	_ "embed"
	"encoding/json"
	"fmt"
	"html"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"
	"github.com/rs/zerolog"

	"github.com/stoganet/stoga-bot/internal/agent"
)

const (
	model     = anthropic.ModelClaudeSonnet5_5
	maxTokens = 16000
)

//go:embed system.md
var system string

type Client struct {
	api anthropic.Client
}

func New(apiKey string, opts ...option.RequestOption) *Client {
	return &Client{api: anthropic.NewClient(append([]option.RequestOption{option.WithAPIKey(apiKey)}, opts...)...)}
}

func (c *Client) Encode(msgs []agent.Message) (agent.Entry, error) {
	blocks := make([]anthropic.BetaContentBlockParamUnion, len(msgs))
	for i, m := range msgs {
		blocks[i] = anthropic.NewBetaTextBlock(formatMessage(m))
	}
	entry, err := json.Marshal(anthropic.NewBetaUserMessage(blocks...))
	if err != nil {
		return nil, fmt.Errorf("marshal user entry: %w", err)
	}
	return entry, nil
}

// Escaping keeps a message from closing its tag and posing as another sender. Only < and > need it:
// xml.EscapeText would also turn newlines, quotes and & into entities the model then reads.
var escapeText = strings.NewReplacer("<", "&lt;", ">", "&gt;")

func formatMessage(m agent.Message) string {
	return fmt.Sprintf("<message sender=\"%s\" sent=\"%s\">\n%s\n</message>",
		html.EscapeString(m.Sender), m.Sent.UTC().Format(time.RFC3339), escapeText.Replace(m.Text))
}

func (c *Client) Complete(ctx context.Context, entries []agent.Entry) (agent.Completion, error) {
	start := time.Now()
	resp, err := c.api.Beta.Messages.New(ctx, anthropic.BetaMessageNewParams{
		Model:        model,
		MaxTokens:    maxTokens,
		System:       []anthropic.BetaTextBlockParam{{Text: system}},
		OutputConfig: anthropic.BetaOutputConfigParam{Effort: anthropic.BetaOutputConfigEffortLow},
		CacheControl: anthropic.NewBetaCacheControlEphemeralParam(),
		ContextManagement: anthropic.BetaContextManagementConfigParam{
			Edits: []anthropic.BetaContextManagementConfigEditUnionParam{
				{OfCompact20260112: &anthropic.BetaCompact20260112EditParam{}},
			},
		},
		Fallbacks: anthropic.BetaFallbacksParamOfDefault(),
		Betas: []anthropic.AnthropicBeta{
			anthropic.AnthropicBetaCompact2026_01_12,
			anthropic.AnthropicBetaServerSideFallback2026_07_01,
		},
	}, option.WithJSONSet("messages", entries))
	if err != nil {
		return agent.Completion{}, fmt.Errorf("create message: %w", err)
	}
	zerolog.Ctx(ctx).Info().
		Str("model", string(resp.Model)).
		Str("stop_reason", string(resp.StopReason)).
		RawJSON("usage", []byte(resp.Usage.RawJSON())).
		Dur("duration", time.Since(start)).
		Msg("model answered")
	switch resp.StopReason {
	case anthropic.BetaStopReasonEndTurn:
	case anthropic.BetaStopReasonRefusal:
		return agent.Completion{}, agent.ErrRefused
	case anthropic.BetaStopReasonMaxTokens, anthropic.BetaStopReasonModelContextWindowExceeded:
		return agent.Completion{}, agent.ErrTruncated
	default:
		return agent.Completion{}, fmt.Errorf("%w: stop reason %q", agent.ErrNoAnswer, resp.StopReason)
	}

	var texts []string
	for _, block := range resp.Content {
		if text, ok := block.AsAny().(anthropic.BetaTextBlock); ok {
			texts = append(texts, text.Text)
		}
	}
	entry, err := json.Marshal(resp.ToParam())
	if err != nil {
		return agent.Completion{}, fmt.Errorf("marshal reply entry: %w", err)
	}
	return agent.Completion{Entry: entry, Text: strings.Join(texts, "\n\n")}, nil
}
