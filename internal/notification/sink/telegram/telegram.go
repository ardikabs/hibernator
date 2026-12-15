/*
Copyright 2026 Ardika Saputro.
Licensed under the Apache License, Version 2.0.
*/

package telegram

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"github.com/go-telegram/bot"
	"github.com/go-telegram/bot/models"
	"k8s.io/utils/ptr"

	"github.com/ardikabs/hibernator/internal/notification/sink"
	"github.com/ardikabs/hibernator/pkg/ratelimit"
)

const (
	// SinkType is the identifier for the Telegram sink.
	SinkType = "telegram"
)

// Option configures a Sink.
type Option func(*Sink)

// WithHTTPClient overrides the HTTP client used for Telegram Bot API requests.
// Use this in tests or to supply a custom transport/timeout.
func WithHTTPClient(client *http.Client) Option {
	return func(s *Sink) {
		s.client = client
	}
}

// withServerURL sets a custom Telegram Bot API base URL (for testing only).
func withServerURL(url string) Option {
	return func(s *Sink) {
		s.serverURL = url
	}
}

// Sink sends notifications to Telegram via the go-telegram/bot SDK.
type Sink struct {
	renderer  sink.Renderer
	client    *http.Client
	serverURL string
}

// New creates a new Telegram sink.
// renderer is a required first-class parameter — Telegram always needs template
// rendering to produce formatted messages.
// There is no default HTTP client: the caller must supply one via WithHTTPClient
// (production: the retryable client built by notification.New from the central
// httpclient factory). New panics without one, because a silent fallback to a
// retry-less default client is exactly what the central factory exists to prevent.
func New(renderer sink.Renderer, opts ...Option) *Sink {
	s := &Sink{renderer: renderer}
	for _, opt := range opts {
		opt(s)
	}
	if s.client == nil {
		panic("telegram sink: an HTTP client is required (use WithHTTPClient)")
	}
	return s
}

// newWithServerURL creates a Telegram sink pointing at a custom server URL.
// This is an internal helper used exclusively by tests.
func newWithServerURL(renderer sink.Renderer, client *http.Client, serverURL string) *Sink {
	return New(renderer, WithHTTPClient(client), withServerURL(serverURL))
}

// toRatelimitConfig converts the user-facing RateLimitConfig to the internal
// ratelimit.Config.
func toRatelimitConfig(rl *RateLimitConfig) ratelimit.Config {
	if rl == nil {
		return ratelimit.Config{}
	}
	unit := time.Second
	if rl.Unit == "minute" {
		unit = time.Minute
	}
	return ratelimit.Config{
		Rate:  rl.Rate,
		Unit:  unit,
		Burst: rl.Burst,
	}
}

// Type returns the sink type identifier.
func (s *Sink) Type() string {
	return SinkType
}

// Send renders the notification payload using the Telegram template and delivers it
// via the Bot API SDK. If opts.CustomTemplateRef is set, that template is used
// instead of the built-in default.
//
// Rate limiting is applied at the HTTP transport level per key (bot token).
// The rate limit configuration is read from the Secret config and injected
// into the request context via ratelimit.WithRateLimit.
func (s *Sink) Send(ctx context.Context, payload sink.Payload, opts sink.SendOptions) (sink.SendResult, error) {
	var cfg config
	if err := json.Unmarshal(opts.Config, &cfg); err != nil {
		return sink.SendResult{}, fmt.Errorf("parse telegram sink config: %w", err)
	}
	if cfg.Token == "" {
		return sink.SendResult{}, fmt.Errorf("telegram sink config: token is required")
	}
	if cfg.ChatID == "" {
		return sink.SendResult{}, fmt.Errorf("telegram sink config: chat_id is required")
	}

	// Inject rate limit config into context for the HTTP transport.
	// Telegram rate limits are per bot token.
	if cfg.RateLimit != nil {
		ctx = ratelimit.WithRateLimit(ctx, cfg.Token, toRatelimitConfig(cfg.RateLimit))
	}

	var renderOpts []sink.RenderOption
	if opts.CustomTemplate != nil {
		renderOpts = append(renderOpts, sink.WithCustomTemplate(opts.CustomTemplate))
	}

	parseMode := ptr.Deref(cfg.ParseMode, string(models.ParseModeHTML))
	content := s.renderer.Render(ctx, payload, renderOpts...)
	botOpts := []bot.Option{
		bot.WithHTTPClient(0, s.client),
		bot.WithSkipGetMe(),
	}
	if s.serverURL != "" {
		botOpts = append(botOpts, bot.WithServerURL(s.serverURL))
	}

	b, err := bot.New(cfg.Token, botOpts...)
	if err != nil {
		return sink.SendResult{}, fmt.Errorf("create telegram bot client: %w", err)
	}

	// Resolve ChatID: numeric int64 or string channel username (e.g., "@mychannel").
	var chatID any
	if id, err := strconv.ParseInt(cfg.ChatID, 10, 64); err == nil {
		chatID = id
	} else {
		chatID = cfg.ChatID
	}

	params := &bot.SendMessageParams{
		ChatID:    chatID,
		Text:      content,
		ParseMode: models.ParseMode(parseMode),
	}

	if _, err := b.SendMessage(ctx, params); err != nil {
		return sink.SendResult{}, fmt.Errorf("send telegram notification: %w", err)
	}

	return sink.SendResult{}, nil
}
