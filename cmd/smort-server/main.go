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
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/smolboon/smort-code-review/internal/controlplane"
	"github.com/smolboon/smort-code-review/internal/githubpub"
	"github.com/smolboon/smort-code-review/internal/knowledge"
	"github.com/smolboon/smort-code-review/internal/llm"
	"github.com/smolboon/smort-code-review/internal/worker"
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

	addr := resolveListenAddr(getenv)

	publicURL := strings.TrimSpace(getenv("SMORT_PUBLIC_URL"))
	if publicURL == "" {
		publicURL = "https://smort-code-review.vercel.app"
	}

	serverToken := strings.TrimSpace(getenv("SMORT_SERVER_TOKEN"))

	learningsStore, err := openLearningsStore(getenv)
	if err != nil {
		return nil, "", err
	}

	clientFn, err := buildClientFactory(getenv)
	if err != nil {
		return nil, "", err
	}

	dispatcher, err := buildDispatcher(getenv, clientFn, learningsStore)
	if err != nil {
		return nil, "", err
	}

	srv := controlplane.NewServer(controlplane.ServerConfig{
		WebhookSecret:         secret,
		ServerToken:           serverToken,
		PublicURL:             publicURL,
		Dispatcher:            dispatcher,
		Learnings:             learningsStore,
		ClientForInstallation: clientFn,
	})
	return srv, addr, nil
}

func resolveListenAddr(getenv func(string) string) string {
	if addr := strings.TrimSpace(getenv("SMORT_SERVER_ADDR")); addr != "" {
		return addr
	}
	port := strings.TrimSpace(getenv("PORT"))
	if port == "" {
		port = strings.TrimSpace(getenv("SMORT_PORT"))
	}
	if port == "" {
		port = "8080"
	}
	return ":" + port
}

func openLearningsStore(getenv func(string) string) (*knowledge.Store, error) {
	if explicit := strings.TrimSpace(getenv("SMORT_LEARNINGS_PATH")); explicit != "" {
		st, err := knowledge.Open(explicit)
		if err != nil {
			return nil, fmt.Errorf("open SMORT_LEARNINGS_PATH %q: %w", explicit, err)
		}
		return st, nil
	}
	if defaultPath, err := knowledge.DefaultPath(); err == nil {
		if st, err := knowledge.Open(defaultPath); err == nil {
			return st, nil
		}
	}
	return knowledge.Open("")
}

func buildClientFactory(getenv func(string) string) (func(context.Context, int64) (*githubpub.Client, error), error) {
	appID := strings.TrimSpace(getenv("SMORT_GITHUB_APP_ID"))
	privPEM := strings.TrimSpace(getenv("SMORT_GITHUB_PRIVATE_KEY"))
	if privPEM == "" {
		privPEM = strings.TrimSpace(getenv("SMORT_GITHUB_APP_PRIVATE_KEY"))
	}
	if privPEM == "" {
		if path := strings.TrimSpace(getenv("SMORT_GITHUB_PRIVATE_KEY_FILE")); path != "" {
			raw, err := os.ReadFile(path)
			if err != nil {
				return nil, fmt.Errorf("read SMORT_GITHUB_PRIVATE_KEY_FILE: %w", err)
			}
			privPEM = string(raw)
		}
	}

	apiBase := strings.TrimSpace(getenv("SMORT_GITHUB_API_URL"))
	gqlURL := strings.TrimSpace(getenv("SMORT_GITHUB_GRAPHQL_URL"))
	configureClient := func(c *githubpub.Client) *githubpub.Client {
		if apiBase != "" {
			c.BaseURL = apiBase
		}
		if gqlURL != "" {
			c.GraphQLURL = gqlURL
		}
		return c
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
			BaseURL:    apiBase,
		}
		return func(ctx context.Context, installationID int64) (*githubpub.Client, error) {
			tok, err := minter.InstallationToken(ctx, installationID)
			if err != nil {
				return nil, err
			}
			return configureClient(githubpub.NewClient(tok)), nil
		}, nil
	}

	if fallbackToken := strings.TrimSpace(getenv("GITHUB_TOKEN")); fallbackToken != "" {
		return func(_ context.Context, _ int64) (*githubpub.Client, error) {
			return configureClient(githubpub.NewClient(fallbackToken)), nil
		}, nil
	}

	return nil, nil
}

func buildLLMFromEnv(getenv func(string) string) (llm.LLMClient, string, string) {
	url := strings.TrimSpace(getenv("SMORT_LLM_URL"))
	token := strings.TrimSpace(getenv("SMORT_LLM_AUTH_TOKEN"))
	if token == "" {
		token = strings.TrimSpace(getenv("SMORT_LLM_TOKEN"))
	}
	model := strings.TrimSpace(getenv("SMORT_LLM_MODEL"))
	if url == "" || model == "" {
		return nil, "", ""
	}

	useAnthropic := strings.TrimSpace(getenv("SMORT_LLM_USE_ANTHROPIC"))
	if useAnthropic == "" {
		useAnthropic = strings.TrimSpace(getenv("SMORT_USE_ANTHROPIC"))
	}
	protocol := llm.NormalizeProtocol(getenv("SMORT_LLM_PROTOCOL"))
	if protocol == "" {
		if isTruthyEnv(useAnthropic) {
			protocol = llm.ProtocolAnthropic
		} else {
			protocol = llm.ProtocolOpenAIChatCompletions
		}
	}
	provider := strings.TrimSpace(getenv("SMORT_LLM_PROVIDER"))
	if provider == "" {
		provider = protocol
	}

	ep := llm.ResolvedEndpoint{
		URL:      url,
		Token:    token,
		Model:    model,
		Provider: provider,
		Protocol: protocol,
	}
	return llm.NewLLMClient(ep, nil, nil), model, provider
}

func isTruthyEnv(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func buildDispatcher(
	getenv func(string) string,
	clientFn func(context.Context, int64) (*githubpub.Client, error),
	learningsStore *knowledge.Store,
) (controlplane.Dispatcher, error) {
	driver := strings.ToLower(strings.TrimSpace(getenv("SMORT_WORKER_DRIVER")))
	switch driver {
	case "", "local":
		ld := &controlplane.LocalDispatcher{}
		if raw := strings.TrimSpace(getenv("SMORT_LOCAL_CONCURRENCY")); raw != "" {
			if n, err := strconv.Atoi(raw); err == nil && n > 0 {
				ld.MaxConcurrency = n
			}
		}
		if clientFn != nil {
			llmClient, modelName, providerName := buildLLMFromEnv(getenv)
			cloneURLOverride := strings.TrimSpace(getenv("SMORT_CLONE_URL"))
			ld.Handler = func(jobCtx context.Context, job controlplane.Job) error {
				ghClient, err := clientFn(jobCtx, job.InstallationID)
				if err != nil {
					log.Printf("smort-server local worker job %s (%s): github client: %v", job.ID, job.Kind, err)
					return fmt.Errorf("github client for installation %d: %w", job.InstallationID, err)
				}
				cloneURL := cloneURLOverride
				if cloneURL == "" {
					cloneURL = fmt.Sprintf("https://github.com/%s/%s.git", job.Owner, job.Repo)
				}
				if err := worker.Execute(jobCtx, job, worker.Deps{
					GitHubClient: ghClient,
					LLMClient:    llmClient,
					Model:        modelName,
					Provider:     providerName,
					Learnings:    learningsStore,
					CloneURL:     cloneURL,
					GitToken:     ghClient.Token,
				}); err != nil {
					log.Printf("smort-server local worker job %s (%s) failed: %v", job.ID, job.Kind, err)
					return err
				}
				return nil
			}
		}
		return ld, nil
	case "github-actions":
		token := strings.TrimSpace(getenv("SMORT_GITHUB_DISPATCH_TOKEN"))
		if token == "" {
			token = strings.TrimSpace(getenv("GITHUB_TOKEN"))
		}
		return &controlplane.GitHubActionsDispatcher{
			BaseURL:   strings.TrimSpace(getenv("SMORT_GITHUB_API_URL")),
			Token:     token,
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
