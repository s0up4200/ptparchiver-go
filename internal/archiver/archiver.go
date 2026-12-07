package archiver

import (
	"context"
	"fmt"
	"net/http"
	"os"
	"time"

	"github.com/docker/go-units"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/s0up4200/ptparchiver-go/internal/client"
	"github.com/s0up4200/ptparchiver-go/internal/config"
)

func init() {
	log.Logger = log.Output(zerolog.ConsoleWriter{Out: os.Stdout, TimeFormat: time.RFC3339})
}

type Client struct {
	cfg        *config.Config
	clients    map[string]client.TorrentClient
	httpClient *http.Client
	log        zerolog.Logger
}

const serverVersion = "0.10.0"

func NewClient(cfg *config.Config, ver, commit, date string, opts ...Option) (*Client, error) {
	var options clientOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&options)
		}
	}

	logger := log.With().Logger()
	logger.Info().
		Str("buildVersion", ver).
		Str("serverVersion", serverVersion).
		Msg("initializing PTP archiver")

	clients := make(map[string]client.TorrentClient)

	activeClients := make(map[string]struct{})
	for _, container := range cfg.Containers {
		if clientName := container.EffectiveClient(); clientName != "" {
			activeClients[clientName] = struct{}{}
		}
	}

	for name, qbitConfig := range cfg.QBitClients {
		if _, isActive := activeClients[name]; !isActive {
			logger.Debug().
				Str("client", name).
				Msg("skipping unused qBittorrent client")
			continue
		}

		logger.Debug().
			Str("client", name).
			Msg("connecting to qBittorrent client")

		qb, err := client.NewQBitClient(
			qbitConfig.URL,
			qbitConfig.Username,
			qbitConfig.Password,
			qbitConfig.BasicUser,
			qbitConfig.BasicPass,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize qbittorrent client %s: %w", name, err)
		}

		logger.Info().
			Str("client", name).
			Msg("successfully connected to qBittorrent client")

		clients[name] = qb
	}

	for name, rtorrConfig := range cfg.RTorrClients {
		if _, isActive := activeClients[name]; !isActive {
			logger.Debug().
				Str("client", name).
				Msg("skipping unused rTorrent client")
			continue
		}

		logger.Debug().
			Str("client", name).
			Msg("connecting to rTorrent client")

		rt, err := client.NewRTorrentClient(
			rtorrConfig.URL,
			rtorrConfig.BasicUser,
			rtorrConfig.BasicPass,
		)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize rtorrent client %s: %w", name, err)
		}

		logger.Info().
			Str("client", name).
			Msg("successfully connected to rTorrent client")

		clients[name] = rt
	}

	for name, delugeConfig := range cfg.DelugeClients {
		if _, isActive := activeClients[name]; !isActive {
			logger.Debug().
				Str("client", name).
				Msg("skipping unused Deluge client")
			continue
		}

		logger.Debug().
			Str("client", name).
			Msg("connecting to Deluge client")

		dc, err := client.NewDelugeClient(delugeConfig)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize deluge client %s: %w", name, err)
		}

		logger.Info().
			Str("client", name).
			Msg("successfully connected to Deluge client")

		clients[name] = dc
	}

	return &Client{
		cfg:        cfg,
		clients:    clients,
		httpClient: newPTPHTTPClient(options.httpClient),
		log:        logger,
	}, nil
}

func (c *Client) FetchForContainer(ctx context.Context, name string) error {
	container, ok := c.cfg.Containers[name]
	if !ok {
		c.log.Error().Str("container", name).Msg("container not found")
		return fmt.Errorf("container %s not found", name)
	}

	// Get or create appropriate client
	var torrentClient client.TorrentClient
	var err error

	if container.UsesWatchDir() {
		torrentClient, err = client.NewWatchDirClient(container.WatchDir)
		if err != nil {
			c.log.Error().Err(err).Str("watchDir", container.WatchDir).Msg("failed to create watch directory client")
			return fmt.Errorf("failed to create watch directory client: %w", err)
		}
	} else if clientName := container.EffectiveClient(); clientName != "" {
		torrentClient, ok = c.clients[clientName]
		if !ok {
			c.log.Error().Str("client", clientName).Msg("client not found")
			return fmt.Errorf("client %s not found", clientName)
		}
	} else {
		c.log.Error().Str("container", name).Msg("container must specify either watchDir or client")
		return fmt.Errorf("container %s must specify either watchDir or client", name)
	}

	_, isQbit := torrentClient.(*client.QBitClient)
	_, isRtorr := torrentClient.(*client.RTorrentClient)

	if (isQbit || isRtorr) && container.MaxStalled > 0 {
		stalledCount, err := torrentClient.CountStalledTorrents(container.Category)
		if err != nil {
			return err
		}

		c.log.Debug().
			Str("container", name).
			Str("category", container.Category).
			Int("stalledCount", stalledCount).
			Int("maxStalled", container.MaxStalled).
			Msg("checking stalled downloads")

		if stalledCount >= container.MaxStalled {
			c.log.Info().
				Str("container", name).
				Str("category", container.Category).
				Int("stalledCount", stalledCount).
				Int("maxStalled", container.MaxStalled).
				Msg("skipping fetch due to too many stalled downloads")
			return nil
		}
	}

	spaceReporter, checksSpace := torrentClient.(client.FreeSpaceReporter)
	var freeSpace uint64
	if checksSpace {
		freeSpace, err = spaceReporter.GetFreeSpace()
		if err != nil {
			c.log.Error().
				Err(err).
				Str("container", name).
				Msg("failed to get free space, not requesting a torrent from PTP")
			return fmt.Errorf("check free space: %w", err)
		}
		if freeSpace == 0 {
			c.log.Warn().
				Str("container", name).
				Msg("no free space left, not requesting a torrent from PTP")
			return nil
		}
	}

	c.log.Info().
		Str("container", name).
		Msg("fetching torrent for container")

	fetched, err := c.FetchTorrent(ctx, name, container)
	if err != nil {
		c.log.Error().
			Err(err).
			Str("container", name).
			Msg("failed to fetch torrent from PTP")
		return fmt.Errorf("failed to fetch torrent: %w", err)
	}

	if checksSpace {
		freeSpace, err = spaceReporter.GetFreeSpace()
		if err != nil {
			c.log.Error().
				Err(err).
				Str("container", name).
				Str("torrentID", fetched.ID).
				Str("torrentName", fetched.Name).
				Msg("PTP assigned a torrent but free space could not be checked; it was not added")
			return fmt.Errorf("check free space for PTP-assigned torrent %s (%s): %w", fetched.ID, fetched.Name, err)
		}

		requiredSpace := uint64(float64(fetched.TotalSize) * 1.1)

		c.log.Debug().
			Str("container", name).
			Str("torrentID", fetched.ID).
			Str("availableSpace", units.HumanSize(float64(freeSpace))).
			Str("requiredSpace", units.HumanSize(float64(requiredSpace))).
			Str("torrentSize", units.HumanSize(float64(fetched.TotalSize))).
			Msg("checking disk space")

		if freeSpace < requiredSpace {
			c.log.Error().
				Str("container", name).
				Str("torrentID", fetched.ID).
				Str("torrentName", fetched.Name).
				Str("freeSpace", units.HumanSize(float64(freeSpace))).
				Str("requiredSpace", units.HumanSize(float64(requiredSpace))).
				Msg("PTP assigned a torrent that does not fit in the free space; it was not added")
			return fmt.Errorf("PTP assigned torrent %s (%s) but free space %s is below the required %s",
				fetched.ID, fetched.Name, units.HumanSize(float64(freeSpace)), units.HumanSize(float64(requiredSpace)))
		}
	} else {
		c.log.Debug().
			Str("container", name).
			Str("torrentID", fetched.ID).
			Str("torrentSize", units.HumanSize(float64(fetched.TotalSize))).
			Msg("client cannot report free space, skipping disk space check")
	}

	opts := client.AddOptions{
		Category:  container.Category,
		Tags:      container.Tags,
		Paused:    container.StartPaused || container.AddPaused,
		TorrentID: fetched.ID,
	}

	if err := torrentClient.AddTorrent(fetched.Data, fetched.Name, opts); err != nil {
		c.log.Error().
			Err(err).
			Str("container", name).
			Str("torrentID", fetched.ID).
			Str("torrentName", fetched.Name).
			Msg("PTP assigned a torrent but adding it to the client failed")
		return fmt.Errorf("add PTP-assigned torrent %s (%s): %w", fetched.ID, fetched.Name, err)
	}

	c.log.Info().
		Str("container", name).
		Str("torrentID", fetched.ID).
		Str("torrent", fetched.Name).
		Str("size", units.HumanSize(float64(fetched.TotalSize))).
		Msg("successfully added torrent")

	return nil
}

func (c *Client) FetchAll(ctx context.Context) error {
	var errors []error
	containers := make([]string, 0, len(c.cfg.Containers))

	for name := range c.cfg.Containers {
		containers = append(containers, name)
	}

	c.log.Debug().
		Int("containerCount", len(containers)).
		Msg("starting fetch for all containers")

	for i, name := range containers {
		c.log.Debug().
			Str("container", name).
			Int("index", i+1).
			Int("total", len(containers)).
			Msg("processing container")

		if err := c.FetchForContainer(ctx, name); err != nil {
			errors = append(errors, fmt.Errorf("%s: %w", name, err))
		}

		// only sleep if this isn't the last container
		if i < len(containers)-1 {
			c.log.Debug().
				Int("seconds", c.cfg.FetchSleep).
				Msg("sleeping between container fetches")
			time.Sleep(time.Duration(c.cfg.FetchSleep) * time.Second)
		}
	}

	if len(errors) > 0 {
		c.log.Error().
			Int("failedCount", len(errors)).
			Errs("errors", errors).
			Msg("failed to fetch for some containers")
		return nil
	}

	c.log.Info().Msg("successfully completed fetch for all containers")
	return nil
}
