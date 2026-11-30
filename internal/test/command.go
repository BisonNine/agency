/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package test

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"github.com/spf13/cobra"
	"go.bison9.com/agent/models"
	"go.bison9.com/agent/modelspec"
	"go.bison9.com/agent/spawnllm"

	"go.bison9.com/agency/config"
	"go.bison9.com/agency/global"
	"go.bison9.com/agency/internal"
	"go.bison9.com/agency/providers"
)

const testPrompt = `Reply with only the single word: OK`

const defaultTestTimeout = 30 * time.Second

type result struct {
	modelName string
	ok        bool
	response  string
	err       string
	elapsed   time.Duration
}

func NewTestCommand() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "test",
		Short: "Run diagnostic tests",
	}

	cmd.AddCommand(newModelsCommand())
	cmd.AddCommand(newModelCommand())

	return cmd
}

func newModelsCommand() *cobra.Command {
	var timeout int

	cmd := &cobra.Command{
		Use:   "models",
		Short: "Test connectivity to all enabled models",
		Long: `Sends a simple prompt to every enabled model in models and reports which are reachable.

Each model is asked to reply with "OK".`,
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.LoadConfig(internal.GetConfigPath())
			if err != nil {
				return fmt.Errorf("failed to load config: %w", err)
			}

			if len(cfg.Models) == 0 {
				fmt.Println("No models configured in models.")
				return nil
			}

			deadline := time.Duration(timeout) * time.Second

			if len(args) == 1 {
				return testOne(cfg, args[0], deadline)
			}

			return testAll(cfg, deadline)
		},
	}

	cmd.Flags().IntVarP(&timeout, "timeout", "t", int(defaultTestTimeout.Seconds()),
		"Timeout in seconds per model")

	return cmd
}

func newModelCommand() *cobra.Command {
	var timeout int

	cmd := &cobra.Command{
		Use:   "model <model_name>",
		Short: "Test connectivity to a specific model",
		Args:  cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.LoadConfig(internal.GetConfigPath())
			if err != nil {
				return fmt.Errorf("failed to load config: %w", err)
			}
			return testOne(cfg, args[0], time.Duration(timeout)*time.Second)
		},
	}

	cmd.Flags().IntVarP(&timeout, "timeout", "t", int(defaultTestTimeout.Seconds()),
		"Timeout in seconds per model")

	return cmd
}

func testOne(cfg *config.Config, name string, deadline time.Duration) error {
	for _, mc := range cfg.Models {
		if mc.ModelName == name {
			if !mc.Enabled {
				return fmt.Errorf("model %q is disabled", name)
			}
			cat := providers.NewCatalogBuilder(nil, nil).Build(cfg)
			defer closeCatalog(cat)
			printResults([]result{testModel(cfg, cat, mc, deadline)})
			return nil
		}
	}
	return fmt.Errorf("model %q not found in models", name)
}

func testAll(cfg *config.Config, deadline time.Duration) error {
	var enabled []modelspec.Model
	for _, mc := range cfg.Models {
		if mc.Enabled {
			enabled = append(enabled, mc)
		}
	}
	disabledCount := len(cfg.Models) - len(enabled)

	if len(enabled) == 0 {
		fmt.Println("No enabled models in models.")
		return nil
	}

	if disabledCount > 0 {
		fmt.Printf("Testing %d model(s) (%d disabled, skipped) (timeout: %ds)...\n\n",
			len(enabled), disabledCount, int(deadline.Seconds()))
	} else {
		fmt.Printf("Testing %d model(s) (timeout: %ds)...\n\n",
			len(enabled), int(deadline.Seconds()))
	}

	// One catalogue serves every test call, as the service's does.
	cat := providers.NewCatalogBuilder(nil, nil).Build(cfg)
	defer closeCatalog(cat)
	results := make([]result, len(enabled))
	var wg sync.WaitGroup
	for i, mc := range enabled {
		wg.Add(1)
		go func(idx int, mc modelspec.Model) {
			defer wg.Done()
			results[idx] = testModel(cfg, cat, mc, deadline)
		}(i, mc)
	}
	wg.Wait()

	printResults(results)
	return nil
}

func testModel(cfg *config.Config, cat *models.Catalog, mc modelspec.Model, timeout time.Duration) result {
	r := result{modelName: mc.ModelName}

	if _, err := cfg.GetProvider(mc.Provider); err != nil {
		r.err = fmt.Sprintf("provider init: %v", err)
		return r
	}
	// The model's client as the catalogue builds it for the service, with no
	// health kept: a test call parks nothing.
	provider, release, err := cat.Client(mc.ModelName)
	if err != nil {
		r.err = fmt.Sprintf("provider init: %v", err)
		return r
	}
	defer release()
	modelID := mc.Model

	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	messages := []spawnllm.Message{
		{Role: "user", Content: testPrompt},
	}

	start := time.Now()
	resp, err := provider.Chat(ctx, global.NoOwnerIdentity(global.DefaultBilling), messages, nil, modelID, nil)
	r.elapsed = time.Since(start)

	if err != nil {
		r.err = err.Error()
		return r
	}

	r.response = strings.TrimSpace(resp.Content)
	r.ok = true
	return r
}

func printResults(results []result) {
	passCount := 0
	for _, r := range results {
		if r.ok {
			passCount++
		}
	}

	fmt.Printf("%-30s  %-8s  %-8s  %s\n", "MODEL", "STATUS", "TIME", "RESPONSE/ERROR")
	fmt.Printf("%-30s  %-8s  %-8s  %s\n",
		strings.Repeat("-", 30), strings.Repeat("-", 8),
		strings.Repeat("-", 8), strings.Repeat("-", 40))

	for _, r := range results {
		if r.ok {
			fmt.Printf("%-30s  %-8s  %-8s  %s\n",
				r.modelName, "OK", formatDuration(r.elapsed), r.response)
		} else {
			fmt.Printf("%-30s  %-8s  %-8s  %s\n",
				r.modelName, "FAIL", formatDuration(r.elapsed), r.err)
		}
	}

	fmt.Printf("\n%d/%d models reachable\n", passCount, len(results))
}

func formatDuration(d time.Duration) string {
	if d == 0 {
		return "-"
	}
	if d < time.Second {
		return fmt.Sprintf("%dms", d.Milliseconds())
	}
	return fmt.Sprintf("%.1fs", d.Seconds())
}

// closeCatalog closes cat once the test calls are done: its CLI clients end.
func closeCatalog(cat *models.Catalog) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	if err := cat.Close(ctx); err != nil {
		fmt.Printf("Model clients not closed: %v\n", err)
	}
}
