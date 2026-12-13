package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/s0up4200/ptparchiver-go/internal/archiver"
	"github.com/s0up4200/ptparchiver-go/internal/config"
	"github.com/s0up4200/ptparchiver-go/pkg/version"
	"github.com/spf13/cobra"
)

func init() {
	log.Logger = log.Output(zerolog.ConsoleWriter{Out: os.Stdout, TimeFormat: time.RFC3339})
}

func main() {
	version.Initialize()

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	go func() {
		<-ctx.Done()
		stop()
	}()

	if err := rootCmd.ExecuteContext(ctx); err != nil {
		os.Exit(1)
	}
}

var (
	cfgFile string
	debug   bool

	rootCmd = &cobra.Command{
		Use:          "ptparchiver",
		Short:        "PTP Archiver downloads and manages torrents from PTP",
		SilenceUsage: true,
		CompletionOptions: cobra.CompletionOptions{
			DisableDefaultCmd: true,
		},
		PersistentPreRun: func(cmd *cobra.Command, args []string) {
			zerolog.SetGlobalLevel(zerolog.InfoLevel)
			if debug {
				zerolog.SetGlobalLevel(zerolog.DebugLevel)
			}
		},
	}

	fetchCmd = &cobra.Command{
		Use:   "fetch [container]",
		Short: "Fetch torrents for specified container or all containers",
		Args:  cobra.MaximumNArgs(1),
		RunE:  runFetch,
		Example: `  # Fetch torrents for all containers
  ptparchiver fetch

  # Fetch torrents for a specific container
  ptparchiver fetch hetzner`,
	}

	initCmd = &cobra.Command{
		Use:   "init",
		Short: "Initialize a new config file",
		RunE:  runInit,
	}

	runCmd = &cobra.Command{
		Use:   "run",
		Short: "Run the archiver service continuously",
		RunE:  runService,
		Example: `  # Run the archiver service with default interval
  ptparchiver run

  # Run with custom interval (in minutes)
  ptparchiver run --interval 30`,
	}

	interval int

	versionCmd = &cobra.Command{
		Use:   "version",
		Short: "Show version information and check for updates",
		RunE:  runVersion,
	}
)

func init() {
	rootCmd.PersistentFlags().StringVar(&cfgFile, "config", "", "config file path")
	rootCmd.PersistentFlags().BoolVar(&debug, "debug", false, "enable debug logging")

	setupGroup := &cobra.Group{
		ID:    "setup",
		Title: "Configuration Commands:",
	}

	operationGroup := &cobra.Group{
		ID:    "operation",
		Title: "Archival Commands:",
	}

	rootCmd.AddGroup(setupGroup, operationGroup)

	initCmd.GroupID = "setup"
	runCmd.GroupID = "operation"
	fetchCmd.GroupID = "operation"

	rootCmd.AddCommand(initCmd)
	rootCmd.AddCommand(runCmd)
	rootCmd.AddCommand(fetchCmd)
	rootCmd.AddCommand(versionCmd)

	runCmd.Flags().IntVar(&interval, "interval", config.DefaultInterval, "fetch interval in minutes")
}

func findConfig(logger zerolog.Logger) (string, error) {
	if cfgFile != "" {
		return cfgFile, nil
	}

	// Check current directory
	if _, err := os.Stat("config.yaml"); err == nil {
		return "config.yaml", nil
	}

	// Check ~/.config/ptparchiver-go/
	home, err := os.UserHomeDir()
	if err != nil {
		logger.Error().Err(err).Msg("could not determine home directory")
		return "", err
	}

	configDir := filepath.Join(home, ".config", "ptparchiver-go")
	configPath := filepath.Join(configDir, "config.yaml")
	if _, err := os.Stat(configPath); err == nil {
		return configPath, nil
	}

	logger.Error().Str("config_dir", configDir).Msg("no config file found")
	return "", fmt.Errorf("no config file found in current directory or %s", configDir)
}

func loadConfig(path string, logger zerolog.Logger) (*config.Config, error) {
	logger.Debug().Str("path", path).Msg("loading config file")
	cfg, err := config.Load(path, logger)
	if err != nil {
		logger.Error().Err(err).Str("path", path).Msg("failed to load config file")
		return nil, err
	}
	return cfg, nil
}

func commandContext(cmd *cobra.Command) context.Context {
	if ctx := cmd.Context(); ctx != nil {
		return ctx
	}
	return context.Background()
}

func runFetch(cmd *cobra.Command, args []string) error {
	logger := log.With().Str("mode", "fetch").Logger()
	configPath, err := findConfig(logger)
	if err != nil {
		return err
	}

	cfg, err := loadConfig(configPath, logger)
	if err != nil {
		return err
	}

	ctx := commandContext(cmd)
	client, err := archiver.NewClient(cfg, version.Version, logger)
	if err != nil {
		logger.Error().Err(err).Msg("failed to create client")
		return fmt.Errorf("failed to create client: %w", err)
	}

	if len(args) == 0 {
		return client.FetchAll(ctx)
	}

	return client.FetchForContainer(ctx, args[0])
}

func runInit(cmd *cobra.Command, args []string) error {
	configPath := cfgFile
	if configPath == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			log.Error().Err(err).Msg("could not determine home directory")
			return fmt.Errorf("determine home directory: %w", err)
		}
		configPath = filepath.Join(home, ".config", "ptparchiver-go", "config.yaml")
	}

	if err := config.InitFile(configPath); err != nil {
		log.Error().Err(err).Str("path", configPath).Msg("failed to initialize config file")
		return err
	}

	log.Info().Str("path", configPath).Msg("created new config file")
	log.Info().Msg("remember to edit the config file and add your PTP API credentials")
	return nil
}

func runService(cmd *cobra.Command, args []string) error {
	logger := log.With().Str("mode", "run").Logger()
	configPath, err := findConfig(logger)
	if err != nil {
		return err
	}

	cfg, err := loadConfig(configPath, logger)
	if err != nil {
		return err
	}

	intervalDuration, err := config.ResolveInterval(cmd.Flags().Changed("interval"), interval, cfg.Interval)
	if err != nil {
		logger.Error().Err(err).Msg("invalid service interval")
		return err
	}
	serviceInterval := int(intervalDuration / time.Minute)

	logger.Info().
		Int("interval", serviceInterval).
		Str("schedule", fmt.Sprintf("every %d minutes", serviceInterval)).
		Msg("starting archiver service")

	client, err := archiver.NewClient(cfg, version.Version, logger)
	if err != nil {
		return fmt.Errorf("failed to create client: %w", err)
	}

	return client.Run(commandContext(cmd), intervalDuration)
}

func runVersion(cmd *cobra.Command, args []string) error {
	_, err := version.CheckForUpdates(cmd.Context(), version.GitHubAPIURL, "s0up4200", "ptparchiver-go")
	return err
}
