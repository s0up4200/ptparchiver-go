package archiver

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"time"

	"github.com/docker/go-units"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/s0up4200/ptparchiver-go/internal/client"
	"github.com/s0up4200/ptparchiver-go/internal/config"
	"github.com/s0up4200/ptparchiver-go/internal/ptp"
)

func init() {
	log.Logger = log.Output(zerolog.ConsoleWriter{Out: os.Stdout, TimeFormat: time.RFC3339})
}

type ClientOpener interface {
	Open(ctx context.Context, container config.Container) (client.TorrentClient, error)
}

type PTPSource interface {
	Fetch(ctx context.Context, request ptp.FetchRequest) (ptp.FetchedTorrent, error)
}

type Option func(*clientOptions)

type clientOptions struct {
	opener ClientOpener
	source PTPSource
}

func WithPTPSource(source PTPSource) Option {
	return func(o *clientOptions) {
		o.source = source
	}
}

func WithClientOpener(opener ClientOpener) Option {
	return func(o *clientOptions) {
		o.opener = opener
	}
}

type Client struct {
	cfg     *config.Config
	opener  ClientOpener
	source  PTPSource
	clients map[string]client.TorrentClient
	log     zerolog.Logger
}

func NewClient(ctx context.Context, cfg *config.Config, ver string, opts ...Option) (*Client, error) {
	var options clientOptions
	for _, opt := range opts {
		if opt != nil {
			opt(&options)
		}
	}
	opener := options.opener
	if opener == nil {
		opener = client.NewOpener(cfg)
	}

	logger := log.With().Logger()
	logger.Info().
		Str("buildVersion", ver).
		Str("serverVersion", ptp.ServerVersion).
		Msg("initializing PTP archiver")

	source := options.source
	if source == nil {
		ptpSource, err := ptp.New(cfg.BaseURL, cfg.ApiUser, cfg.ApiKey)
		if err != nil {
			return nil, err
		}
		source = ptpSource
	}

	c := &Client{
		cfg:     cfg,
		opener:  opener,
		source:  source,
		clients: make(map[string]client.TorrentClient),
		log:     logger,
	}

	activeClients := make(map[string]config.Container)
	for _, name := range slices.Sorted(maps.Keys(cfg.Containers)) {
		container := cfg.Containers[name]
		clientName := container.EffectiveClient()
		if _, seen := activeClients[clientName]; clientName != "" && !seen {
			activeClients[clientName] = container
		}
	}

	for _, name := range slices.Sorted(maps.Keys(activeClients)) {
		logger.Debug().
			Str("client", name).
			Msg("connecting to torrent client")

		tc, err := opener.Open(ctx, activeClients[name])
		if err != nil {
			return nil, errors.Join(err, c.Close())
		}

		logger.Info().
			Str("client", name).
			Msg("successfully connected to torrent client")

		c.clients[name] = tc
	}

	return c, nil
}

func (c *Client) Close() error {
	var errs []error
	for _, name := range slices.Sorted(maps.Keys(c.clients)) {
		if err := c.clients[name].Close(); err != nil {
			errs = append(errs, fmt.Errorf("close client %s: %w", name, err))
		}
	}
	return errors.Join(errs...)
}

func (c *Client) FetchForContainer(ctx context.Context, name string) error {
	container, ok := c.cfg.Containers[name]
	if !ok {
		c.log.Error().Str("container", name).Msg("container not found")
		return fmt.Errorf("container %s not found", name)
	}

	var torrentClient client.TorrentClient
	if container.UsesWatchDir() {
		watchClient, err := c.opener.Open(ctx, container)
		if err != nil {
			c.log.Error().Err(err).Str("watchDir", container.WatchDir).Msg("failed to create watch directory client")
			return err
		}
		defer func() {
			if err := watchClient.Close(); err != nil {
				c.log.Warn().Err(err).Str("container", name).Msg("failed to close watch directory client")
			}
		}()
		torrentClient = watchClient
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

	if counter, countsStalled := torrentClient.(client.StalledCounter); countsStalled && container.MaxStalled > 0 {
		stalledCount, err := counter.CountStalledTorrents(ctx, container.Category)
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
	var err error
	if checksSpace {
		freeSpace, err = spaceReporter.GetFreeSpace(ctx)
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

	fetched, err := c.source.Fetch(ctx, ptp.FetchRequest{
		ContainerName: name,
		ContainerSize: container.Size,
		MaxStalled:    container.MaxStalled,
	})
	if err != nil {
		c.log.Error().
			Err(err).
			Str("container", name).
			Msg("failed to fetch torrent from PTP")
		return fmt.Errorf("failed to fetch torrent: %w", err)
	}

	if checksSpace {
		freeSpace, err = spaceReporter.GetFreeSpace(ctx)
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

	if err := torrentClient.AddTorrent(ctx, fetched.Data, fetched.Name, opts); err != nil {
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
