// SPDX-License-Identifier: Apache-2.0
// Copyright 2026 smolboon / smort-code-review Contributors

// Command smort-server runs Smort's portable GitHub App webhook control plane
// for self-hosted deployments (Docker Compose, Kubernetes, Fly.io, Cloud Run).
package main

import (
	"context"
	"fmt"
	"log"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/smolboon/smort-code-review/internal/controlplane"
	"github.com/smolboon/smort-code-review/internal/githubpub"
)

func main() {
	srv, addr, err := buildServerFromEnv(os.Getenv)
	if err != nil {
		log.Fatalf("smort-server init: %v", err)
	}

	httpServer := &http.Server{
		Addr:              addr,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM)
	defer stop()

	go func() {
		log.Printf("smort-server listening on %s", addr)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("smort-server listen: %v", err)
		}
	}()

	<-ctx.Done()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
}

func buildServerFromEnv(getenv func(string) string) (*controlplane.Server, string, error) {
	secret := strings.TrimSpace(getenv("SMORT_WEBHOOK_SECRET"))
	if secret == "" {
		return nil, "", fmt.Errorf("SMORT_WEBHOOK_SECRET is required")
	}

	port := strings.TrimSpace(getenv("PORT"))
	if port == "" {
		port = strings.TrimSpace(getenv("SMORT_PORT"))
	}
	if port == "" {
		port = "8080"
	}
	addr := ":" + port

	publicURL := strings.TrimSpace(getenv("SMORT_PUBLIC_URL"))
	if publicURL == "" {
		publicURL = "https://smort-code-review.vercel.app"
	}

	clientFn, err := buildClientFactory(getenv)
	if err != nil {
		return nil, "", err
	}

	dispatcher, err := buildDispatcher(getenv)
	if err != nil {
		return nil, "", err
	}

	srv := controlplane.NewServer(controlplane.ServerConfig{
		WebhookSecret:         secret,
		PublicURL:             publicURL,
		Dispatcher:            dispatcher,
		ClientForInstallation: clientFn,
	})
	return srv, addr, nil
}

func buildClientFactory(getenv func(string) string) (func(context.Context, int64) (*githubpub.Client, error), error) {
	appID := strings.TrimSpace(getenv("SMORT_GITHUB_APP_ID"))
	privPEM := strings.TrimSpace(getenv("SMORT_GITHUB_PRIVATE_KEY"))
	if privPEM == "" {
		if path := strings.TrimSpace(getenv("SMORT_GITHUB_PRIVATE_KEY_FILE")); path != "" {
			raw, err := os.ReadFile(path)
			if err != nil {
				return nil, fmt.Errorf("read SMORT_GITHUB_PRIVATE_KEY_FILE: %w", err)
			}
			privPEM = string(raw)
		}
	}

	if appID != "" && privPEM != "" {
		privPEM = strings.ReplaceAll(privPEM, `\n`, "\n")
		key, err := controlplane.ParseRSAPrivateKeyPEM([]byte(privPEM))
		if err != nil {
			return nil, fmt.Errorf("parse GitHub App private key: %w", err)
		}
		minter := &controlplane.AppTokenMinter{
			AppID:      appID,
			PrivateKey: key,
			BaseURL:    strings.TrimSpace(getenv("SMORT_GITHUB_API_URL")),
		}
		return func(ctx context.Context, installationID int64) (*githubpub.Client, error) {
			tok, err := minter.InstallationToken(ctx, installationID)
			if err != nil {
				return nil, err
			}
			c := githubpub.NewClient(tok)
			if base := strings.TrimSpace(getenv("SMORT_GITHUB_API_URL")); base != "" {
				c.BaseURL = base
			}
			return c, nil
		}, nil
	}

	if fallbackToken := strings.TrimSpace(getenv("GITHUB_TOKEN")); fallbackToken != "" {
		return func(_ context.Context, _ int64) (*githubpub.Client, error) {
			c := githubpub.NewClient(fallbackToken)
			if base := strings.TrimSpace(getenv("SMORT_GITHUB_API_URL")); base != "" {
				c.BaseURL = base
			}
			return c, nil
		}, nil
	}

	return nil, nil
}

func buildDispatcher(getenv func(string) string) (controlplane.Dispatcher, error) {
	driver := strings.ToLower(strings.TrimSpace(getenv("SMORT_WORKER_DRIVER")))
	switch driver {
	case "", "local":
		return &controlplane.LocalDispatcher{}, nil
	case "github-actions":
		return &controlplane.GitHubActionsDispatcher{
			BaseURL:   strings.TrimSpace(getenv("SMORT_GITHUB_API_URL")),
			Token:     strings.TrimSpace(getenv("GITHUB_TOKEN")),
			EventType: strings.TrimSpace(getenv("SMORT_GITHUB_DISPATCH_EVENT")),
		}, nil
	case "fly":
		app := strings.TrimSpace(getenv("FLY_WORKER_APP"))
		tok := strings.TrimSpace(getenv("FLY_API_TOKEN"))
		if app == "" || tok == "" {
			return nil, fmt.Errorf("FLY_WORKER_APP and FLY_API_TOKEN are required for SMORT_WORKER_DRIVER=fly")
		}
		return &controlplane.FlyMachinesDispatcher{
			APIToken: tok,
			AppName:  app,
			Image:    strings.TrimSpace(getenv("SMORT_WORKER_IMAGE")),
			Region:   strings.TrimSpace(getenv("FLY_REGION")),
		}, nil
	case "cloudrun":
		runURL := strings.TrimSpace(getenv("CLOUDRUN_JOB_RUN_URL"))
		if runURL == "" {
			return nil, fmt.Errorf("CLOUDRUN_JOB_RUN_URL is required for SMORT_WORKER_DRIVER=cloudrun")
		}
		return &controlplane.CloudRunJobsDispatcher{
			RunURL:    runURL,
			AuthToken: strings.TrimSpace(getenv("CLOUDRUN_AUTH_TOKEN")),
		}, nil
	default:
		return nil, fmt.Errorf("unsupported SMORT_WORKER_DRIVER %q", driver)
	}
}
