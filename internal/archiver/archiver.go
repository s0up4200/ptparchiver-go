package archiver

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
	"time"

	"github.com/docker/go-units"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"

	"github.com/s0up4200/ptparchiver-go/internal/client"
	"github.com/s0up4200/ptparchiver-go/internal/config"
	"github.com/s0up4200/ptparchiver-go/internal/ptp"
)

type ClientOpener interface {
	Open(ctx context.Context, container config.Container) (client.TorrentClient, error)
}

type PTPSource interface {
	Fetch(ctx context.Context, request ptp.FetchRequest) (ptp.FetchedTorrent, error)
}

type Clock interface {
	Now() time.Time
	Sleep(ctx context.Context, d time.Duration) error
}

type systemClock struct{}

func (systemClock) Now() time.Time { return time.Now() }

func (systemClock) Sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

type Option func(*clientOptions)

type clientOptions struct {
	opener ClientOpener
	source PTPSource
	clock  Clock
}

func WithClock(clock Clock) Option {
	return func(o *clientOptions) {
		o.clock = clock
	}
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
	cfg    *config.Config
	opener ClientOpener
	source PTPSource
	clock  Clock
	log    zerolog.Logger
}

func NewClient(cfg *config.Config, ver string, opts ...Option) (*Client, error) {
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

	clock := options.clock
	if clock == nil {
		clock = systemClock{}
	}

	return &Client{cfg: cfg, opener: opener, source: source, clock: clock, log: logger}, nil
}

func (c *Client) FetchForContainer(ctx context.Context, name string) error {
	container, ok := c.cfg.Containers[name]
	if !ok {
		c.log.Error().Str("container", name).Msg("container not found")
		return fmt.Errorf("container %s not found", name)
	}

	if !container.UsesWatchDir() && container.EffectiveClient() == "" {
		c.log.Error().Str("container", name).Msg("container must specify either watchDir or client")
		return fmt.Errorf("container %s must specify either watchDir or client", name)
	}

	torrentClient, err := c.opener.Open(ctx, container)
	if err != nil {
		c.log.Error().Err(err).Str("container", name).Msg("failed to open the torrent client of the container")
		return err
	}
	defer func() {
		if err := torrentClient.Close(); err != nil {
			c.log.Warn().Err(err).Str("container", name).Msg("failed to close the torrent client of the container")
		}
	}()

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

	if err := ctx.Err(); err != nil {
		return fmt.Errorf("stopped before asking PTP for a torrent: %w", err)
	}
	ctx = context.WithoutCancel(ctx)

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
	containers := slices.Sorted(maps.Keys(c.cfg.Containers))
	if len(containers) == 0 {
		c.log.Error().Msg("no containers to fetch for")
		return errors.New("no containers to fetch for")
	}
	c.log.Debug().
		Int("containerCount", len(containers)).
		Msg("starting fetch for all containers")

	var failed []string
	var errs []error
	var stopped error
	for i, name := range containers {
		if i > 0 {
			c.log.Debug().
				Int("seconds", c.cfg.FetchSleep).
				Msg("sleeping between container fetches")
			_ = c.clock.Sleep(ctx, time.Duration(c.cfg.FetchSleep)*time.Second)
		}
		if err := ctx.Err(); err != nil {
			stopped = fmt.Errorf("stopped before container %s: %w", name, err)
			break
		}

		c.log.Debug().
			Str("container", name).
			Int("index", i+1).
			Int("total", len(containers)).
			Msg("processing container")

		if err := c.FetchForContainer(ctx, name); err != nil {
			failed = append(failed, name)
			errs = append(errs, fmt.Errorf("%s: %w", name, err))
		}
	}

	if len(failed) > 0 {
		c.log.Error().
			Int("failedCount", len(failed)).
			Strs("failedContainers", failed).
			Errs("errors", errs).
			Msg("failed to fetch for some containers")
		return errors.Join(fmt.Errorf("fetch failed for %d of %d containers (%s): %w",
			len(failed), len(containers), strings.Join(failed, ", "), errors.Join(errs...)), stopped)
	}
	if stopped != nil {
		return stopped
	}

	c.log.Info().Msg("successfully completed fetch for all containers")
	return nil
}

func (c *Client) Run(ctx context.Context, interval time.Duration) error {
	for {
		started := c.clock.Now()
		_ = c.FetchAll(ctx)
		if ctx.Err() != nil {
			break
		}

		nextRun := started.Add(interval)
		wait := nextRun.Sub(c.clock.Now())
		if wait < 0 {
			wait = 0
			nextRun = c.clock.Now()
		}
		c.log.Info().
			Time("nextRun", nextRun).
			Msgf("scheduling next fetch in %s", formatDuration(wait))

		if err := c.clock.Sleep(ctx, wait); err != nil {
			break
		}
		c.log.Info().Msg("performing scheduled fetch")
	}

	c.log.Info().Msg("archiver service stopped")
	return nil
}

func formatDuration(d time.Duration) string {
	hours := int(d.Hours())
	minutes := int(d.Minutes()) % 60

	if hours > 0 {
		if minutes > 0 {
			return fmt.Sprintf("%d hours %d minutes", hours, minutes)
		}
		return fmt.Sprintf("%d hours", hours)
	}
	return fmt.Sprintf("%d minutes", minutes)
}
