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
	model = anthropic.ModelClaudeSonnet5_5
	// The SDK refuses non-streaming requests above about 21,333 output tokens.
	maxTokens = 21000
	maxRounds = 20
)

var (
	//go:embed system.md
	system string
	// code tells the model about the GitHub tools, so it is left out when the bot has none.
	//go:embed code.md
	code string
)

type Client struct {
	api    anthropic.Client
	system string
}

// New returns a client for the Claude API. withCode adds the instructions for working on code, for a bot that has
// the GitHub tools.
func New(apiKey string, withCode bool, opts ...option.RequestOption) *Client {
	prompt := system
	if withCode {
		prompt += "\n" + code
	}
	return &Client{api: anthropic.NewClient(append([]option.RequestOption{option.WithAPIKey(apiKey)}, opts...)...), system: prompt}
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

func (c *Client) Complete(ctx context.Context, entries []agent.Entry, tools []agent.Tool) (agent.Completion, error) {
	history := make([]anthropic.BetaMessageParam, len(entries))
	for i, e := range entries {
		if err := json.Unmarshal(e, &history[i]); err != nil {
			return agent.Completion{}, fmt.Errorf("decode entry %d: %w", i, err)
		}
	}
	betaTools := make([]anthropic.BetaTool, len(tools))
	for i, t := range tools {
		bt, err := newBetaTool(t)
		if err != nil {
			return agent.Completion{}, err
		}
		betaTools[i] = bt
	}
	runner := c.api.Beta.Messages.NewToolRunner(betaTools, anthropic.BetaToolRunnerParams{
		Model:        model,
		MaxTokens:    maxTokens,
		Messages:     history,
		System:       []anthropic.BetaTextBlockParam{{Text: c.system}},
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
		MaxIterations: maxRounds,
		DisableThread: true,
	})

	var last *anthropic.BetaMessage
	for msg, err := range runner.All(ctx) {
		if err != nil {
			return agent.Completion{}, fmt.Errorf("create message: %w", err)
		}
		zerolog.Ctx(ctx).Info().
			Str("model", string(msg.Model)).
			Str("stop_reason", string(msg.StopReason)).
			RawJSON("usage", []byte(msg.Usage.RawJSON())).
			Msg("model answered")
		last = msg
	}
	if last == nil {
		return agent.Completion{}, agent.ErrNoAnswer
	}
	switch last.StopReason {
	case anthropic.BetaStopReasonEndTurn:
	case anthropic.BetaStopReasonRefusal:
		return agent.Completion{}, agent.ErrRefused
	case anthropic.BetaStopReasonMaxTokens, anthropic.BetaStopReasonModelContextWindowExceeded:
		return agent.Completion{}, agent.ErrTruncated
	case anthropic.BetaStopReasonToolUse:
		return agent.Completion{}, fmt.Errorf("%w: stopped after %d", agent.ErrTooManyRounds, maxRounds)
	default:
		return agent.Completion{}, fmt.Errorf("%w: stop reason %q", agent.ErrNoAnswer, last.StopReason)
	}

	var texts []string
	for _, block := range last.Content {
		if text, ok := block.AsAny().(anthropic.BetaTextBlock); ok {
			texts = append(texts, text.Text)
		}
	}
	turn := runner.Messages()[len(history):]
	out := make([]agent.Entry, len(turn))
	for i, m := range turn {
		entry, err := json.Marshal(m)
		if err != nil {
			return agent.Completion{}, fmt.Errorf("marshal entry: %w", err)
		}
		out[i] = entry
	}
	return agent.Completion{Entries: out, Text: strings.Join(texts, "\n\n")}, nil
}

type betaTool struct {
	agent.Tool
	schema anthropic.BetaToolInputSchemaParam
}

func newBetaTool(t agent.Tool) (betaTool, error) {
	var schema anthropic.BetaToolInputSchemaParam
	if err := json.Unmarshal(t.Schema(), &schema); err != nil {
		return betaTool{}, fmt.Errorf("tool %s schema: %w", t.Name(), err)
	}
	return betaTool{Tool: t, schema: schema}, nil
}

func (t betaTool) InputSchema() anthropic.BetaToolInputSchemaParam { return t.schema }

func (t betaTool) Execute(ctx context.Context, input json.RawMessage) ([]anthropic.BetaToolResultBlockParamContentUnion, error) {
	out, err := t.Run(ctx, input)
	if err != nil {
		return nil, err
	}
	if out == "" {
		out = "(no output)"
	}
	return []anthropic.BetaToolResultBlockParamContentUnion{{OfText: &anthropic.BetaTextBlockParam{Text: out}}}, nil
}
