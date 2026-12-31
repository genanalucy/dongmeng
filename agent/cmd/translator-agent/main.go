package main

import (
	"context"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"translator-agent/internal/ast"
	"translator-agent/internal/cloudauth"
	"translator-agent/internal/config"
	"translator-agent/internal/server"
	"translator-agent/internal/sessionauth"
	"translator-agent/internal/speechlang"
)

// governanceHTTPClient is used for the once-a-second per-session Cloud
// authorization poll. The default transport keeps only two idle connections
// per host, so with more than two live sessions most polls paid for a new
// TCP connection. Per-request deadlines come from the caller's context.
func governanceHTTPClient() *http.Client {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns = 256
	transport.MaxIdleConnsPerHost = 128
	transport.IdleConnTimeout = 90 * time.Second
	return &http.Client{Transport: transport}
}

func allowedOrigins(extra string) map[string]struct{} {
	origins := make(map[string]struct{}, len(server.DefaultOrigins))
	for origin := range server.DefaultOrigins {
		origins[origin] = struct{}{}
	}
	for _, origin := range strings.Split(extra, ",") {
		if normalized := strings.TrimSpace(origin); normalized != "" {
			origins[normalized] = struct{}{}
		}
	}
	return origins
}

func main() {
	logger := slog.New(slog.NewTextHandler(os.Stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	cfg, err := config.Load(os.Getenv)
	if err != nil {
		logger.Error("agent configuration invalid", "error_code", "INVALID_CONFIGURATION")
		os.Exit(1)
	}
	speechLanguages, err := speechlang.FromEnv(os.Getenv)
	if err != nil {
		logger.Error("speech language configuration invalid", "error_code", "INVALID_SPEECH_LANGUAGES")
		os.Exit(1)
	}
	sessionAuthConfig, err := config.LoadSessionAuth(os.Getenv)
	if err != nil {
		logger.Error("session authorization configuration invalid", "error_code", "INVALID_SESSION_AUTH_CONFIGURATION")
		os.Exit(1)
	}
	maxActive, err := config.LoadMaxActive(os.Getenv)
	if err != nil {
		logger.Error("translation limit invalid", "error_code", "INVALID_TRANSLATION_MAX_ACTIVE")
		os.Exit(1)
	}
	var sessionVerifier *sessionauth.Verifier
	if sessionAuthConfig.Enabled {
		sessionVerifier, err = sessionauth.NewVerifier(sessionauth.Config{
			HMACKey: sessionAuthConfig.HMACKey, Issuer: sessionAuthConfig.Issuer, Audience: sessionAuthConfig.Audience,
			ClockSkew: sessionAuthConfig.ClockSkew, MaxLifetime: sessionAuthConfig.MaxLifetime,
		})
		if err != nil {
			logger.Error("session authorization configuration invalid", "error_code", "INVALID_SESSION_AUTH_CONFIGURATION")
			os.Exit(1)
		}
	}

	// The internal Cloud authorization client is wired only when the session
	// auth config also carries the endpoint and service token; a nil interface
	// keeps loopback development runs local-only. The interface is assigned
	// only on success so a typed-nil client can never reach the server.
	var cloudAuthorizer server.CloudAuthorizer
	if sessionAuthConfig.CloudAuthorizeURL != "" {
		cloudClient, err := cloudauth.NewClient(
			sessionAuthConfig.CloudAuthorizeURL, sessionAuthConfig.CloudServiceToken, governanceHTTPClient(),
		)
		if err != nil {
			logger.Error("session authorization configuration invalid", "error_code", "INVALID_SESSION_AUTH_CONFIGURATION")
			os.Exit(1)
		}
		cloudAuthorizer = cloudClient
	}

	astClient := ast.NewConfiguredClient(cfg)
	if _, unavailable := astClient.(ast.UnavailableClient); unavailable && cfg.TranslationProvider != "qwen" {
		environment, _ := config.LoadEnvironment(os.Getenv)
		if environment == "production" {
			logger.Error("official AST codec required in production", "error_code", "AST_CODEC_UNAVAILABLE")
			os.Exit(1)
		}
	}
	agent := server.New(server.Options{
		ASTClient: ast.NewRoutingClient(astClient, cfg),
		Origins:   allowedOrigins(os.Getenv("TRANSLATOR_AGENT_EXTRA_ORIGINS")),
		Logger:    logger, SessionVerifier: sessionVerifier,
		CloudAuthorizer:    cloudAuthorizer,
		SupportedLanguages: speechLanguages,
		MaxActive:          maxActive,
		Governance: server.GovernanceTimings{
			Interval:  sessionAuthConfig.ReauthInterval,
			Timeout:   sessionAuthConfig.ReauthTimeout,
			Tolerance: sessionAuthConfig.ReauthTolerance,
		},
	})
	httpServer := &http.Server{
		Addr:              server.DefaultAddress,
		Handler:           agent.Handler(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
		IdleTimeout:       60 * time.Second,
	}

	listener, err := net.Listen("tcp", server.DefaultAddress)
	if err != nil {
		logger.Error("agent failed to bind", "error_code", "BIND_FAILED")
		os.Exit(1)
	}
	logger.Info("agent started", "event", "listening", "provider", cfg.TranslationProvider)
	if cfg.TranslationProvider == "qwen" {
		logger.Info("translation model selected", "model", "qwen3.8-livetranslate-flash-realtime")
	}

	errCh := make(chan error, 1)
	go func() { errCh <- httpServer.Serve(listener) }()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	select {
	case <-ctx.Done():
		// A second signal stops the process at once.
		stop()
		logger.Info("agent stopping", "event", "draining")
		shutdownCtx, cancel := context.WithTimeout(context.Background(), server.DrainLimit)
		defer cancel()
		// Shutdown closes the port but does not know about running
		// translations: those are WebSockets, which Drain waits for.
		shutdown := make(chan error, 1)
		go func() { shutdown <- httpServer.Shutdown(shutdownCtx) }()
		running, clean := agent.Drain(shutdownCtx, server.DrainGrace)
		logger.Info("agent stopped", "event", "drained", "translations", running, "all_finished", clean)
		if err := <-shutdown; err != nil {
			logger.Error("agent shutdown failed", "error_code", "SHUTDOWN_FAILED")
			os.Exit(1)
		}
	case err := <-errCh:
		if !errors.Is(err, http.ErrServerClosed) {
			logger.Error("agent server failed", "error_code", "SERVER_FAILED")
			os.Exit(1)
		}
	}
}
