package claude

import (
	"context"
	"encoding/json"
	"fmt"
	"html"
	"strings"
	"time"

	"github.com/anthropics/anthropic-sdk-go/v2"
	"github.com/anthropics/anthropic-sdk-go/v2/option"

	"github.com/stoganet/stoga-bot/internal/agent"
	"github.com/stoganet/stoga-bot/internal/history"
)

const (
	model     = anthropic.ModelClaudeSonnet5_5
	maxTokens = 16000
	system    = "You are stoga-bot, a chat assistant for Stoganet users in Matrix. Each user turn holds one or more messages, each wrapped in a <message> tag with its sender and time; answer them together. Keep replies short and in plain text."
)

type Client struct {
	api anthropic.Client
}

func New(apiKey string, opts ...option.RequestOption) *Client {
	return &Client{api: anthropic.NewClient(append([]option.RequestOption{option.WithAPIKey(apiKey)}, opts...)...)}
}

func (c *Client) Encode(msgs []agent.Message) (history.Entry, error) {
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

func (c *Client) Complete(ctx context.Context, entries []history.Entry) (agent.Completion, error) {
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
	switch resp.StopReason {
	case anthropic.BetaStopReasonEndTurn:
	case anthropic.BetaStopReasonRefusal:
		return agent.Completion{}, agent.ErrRefused
	case anthropic.BetaStopReasonMaxTokens, anthropic.BetaStopReasonModelContextWindowExceeded:
		return agent.Completion{}, agent.ErrTruncated
	default:
		return agent.Completion{}, fmt.Errorf("unexpected stop reason %q", resp.StopReason)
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
