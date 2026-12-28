package app

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/anthropics/anthropic-sdk-go/v2"
)

// Suggestion is what Claude could read off the screenshot; nil = couldn't tell.
type Suggestion struct {
	SLPips *float64 `json:"sl_pips"`
	TPPips *float64 `json:"tp_pips"`
	Level  *string  `json:"level"`
	Date   *string  `json:"date"` // YYYY-MM-DD
	Time   *string  `json:"time"` // HH:MM, 24h
	Result *string  `json:"result"`
}

const extractPrompt = `This is a screenshot of a trade, usually drawn with TradingView's Long/Short Position tool: a red stop-loss zone and a green take-profit zone around the entry.

Read these values exactly as printed on the chart:
- sl_pips: the stop-loss distance in pips, from the label on the red (stop) zone.
- tp_pips: the take-profit distance in pips, from the label on the green (target) zone.
- level: the text label of the level the trade was taken from, as written on the chart (for example "M15 CCO").
- date: the date of the entry candle (where the position tool starts), as YYYY-MM-DD, if the chart shows it.
- time: the time of the entry candle as HH:MM in 24-hour format, from the time axis or the crosshair label.
- result: "profit" if price reached the take-profit zone before the stop, "loss" if it hit the stop first.

Use null for anything you cannot read with confidence. Do not convert prices or points into pips.`

const extractSchema = `{
  "type": "object",
  "additionalProperties": false,
  "required": ["sl_pips", "tp_pips", "level", "date", "time", "result"],
  "properties": {
    "sl_pips": {"anyOf": [{"type": "number"}, {"type": "null"}]},
    "tp_pips": {"anyOf": [{"type": "number"}, {"type": "null"}]},
    "level":   {"anyOf": [{"type": "string"}, {"type": "null"}]},
    "date":    {"anyOf": [{"type": "string", "format": "date"}, {"type": "null"}]},
    "time":    {"anyOf": [{"type": "string"}, {"type": "null"}]},
    "result":  {"anyOf": [{"type": "string", "enum": ["profit", "loss"]}, {"type": "null"}]}
  }
}`

var claude = anthropic.NewClient() // reads ANTHROPIC_API_KEY

func extractFromImage(ctx context.Context, img []byte) (*Suggestion, error) {
	resp, err := claude.Beta.Messages.New(ctx, anthropic.BetaMessageNewParams{
		Model:     "claude-opus-5-5", // ponytail: claude-haiku-5-5 is ~10x cheaper if it reads your charts well enough
		MaxTokens: 16000,
		Betas:     []anthropic.AnthropicBeta{anthropic.AnthropicBetaServerSideFallback2026_07_01},
		Fallbacks: anthropic.BetaFallbacksParamOfDefault(),
		OutputConfig: anthropic.BetaOutputConfigParam{
			Effort: anthropic.BetaOutputConfigEffortLow,
			Format: anthropic.BetaJSONOutputFormatParam{Schema: json.RawMessage(extractSchema)},
		},
		Messages: []anthropic.BetaMessageParam{anthropic.NewBetaUserMessage(
			anthropic.NewBetaImageBlock(anthropic.BetaBase64ImageSourceParam{
				Data:      base64.StdEncoding.EncodeToString(img),
				MediaType: anthropic.BetaBase64ImageSourceMediaType(http.DetectContentType(img)),
			}),
			anthropic.NewBetaTextBlock(extractPrompt),
		)},
	})
	if err != nil {
		return nil, err
	}
	switch resp.StopReason {
	case anthropic.BetaStopReasonRefusal:
		return nil, errors.New("claude declined to read the image")
	case anthropic.BetaStopReasonMaxTokens:
		return nil, errors.New("claude ran out of tokens")
	}
	for _, block := range resp.Content {
		if text, ok := block.AsAny().(anthropic.BetaTextBlock); ok {
			var s Suggestion
			if err := json.Unmarshal([]byte(text.Text), &s); err != nil {
				return nil, err
			}
			return &s, nil
		}
	}
	return nil, errors.New("no text in claude response")
}
