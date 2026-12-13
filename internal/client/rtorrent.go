package client

import (
	"context"
	"fmt"

	rtorrent "github.com/autobrr/go-rtorrent"
	"github.com/rs/zerolog"

	"github.com/s0up4200/ptparchiver-go/internal/config"
)

type RTorrentClient struct {
	client *rtorrent.Client
	log    zerolog.Logger
}

func NewRTorrentClient(ctx context.Context, cfg config.RTorrentTarget, logger zerolog.Logger) (*RTorrentClient, error) {
	rt := rtorrent.NewClient(rtorrent.Config{
		Addr:      cfg.URL,
		BasicUser: cfg.BasicUser,
		BasicPass: cfg.BasicPass,
	})

	if _, err := rt.Name(ctx); err != nil {
		logger.Error().Err(err).Str("url", cfg.URL).Msg("failed to connect to rtorrent")
		return nil, fmt.Errorf("failed to connect to rtorrent: %w", err)
	}

	logger.Debug().Str("url", cfg.URL).Msg("connected to rtorrent")
	return &RTorrentClient{client: rt, log: logger}, nil
}

func (c *RTorrentClient) AddTorrent(ctx context.Context, torrentData []byte, name string, opts AddOptions) error {
	c.log.Debug().
		Str("name", name).
		Interface("options", opts).
		Msg("adding torrent to rtorrent")

	var extraArgs []*rtorrent.FieldValue
	if opts.Category != "" {
		extraArgs = append(extraArgs, rtorrent.DLabel.SetValue(opts.Category))
	}

	if opts.Paused {
		if err := c.client.AddTorrentStopped(ctx, torrentData, extraArgs...); err != nil {
			return fmt.Errorf("failed to add torrent: %w", err)
		}
	} else {
		if err := c.client.AddTorrent(ctx, torrentData, extraArgs...); err != nil {
			return fmt.Errorf("failed to add torrent: %w", err)
		}
	}

	return nil
}

func (c *RTorrentClient) CountStalledTorrents(ctx context.Context, category string) (int, error) {
	torrents, err := c.client.GetTorrents(ctx, rtorrent.ViewMain)
	if err != nil {
		return 0, fmt.Errorf("failed to get torrents: %w", err)
	}

	stalledCount := 0
	for _, t := range torrents {
		if t.Label != category || t.Completed {
			continue
		}

		status, err := c.client.GetStatus(ctx, t)
		if err != nil {
			if ctxErr := ctx.Err(); ctxErr != nil {
				return 0, fmt.Errorf("failed to get torrent status: %w", ctxErr)
			}
			return 0, fmt.Errorf("failed to get the status of torrent %s: %w", t.Name, err)
		}

		if !status.Completed && status.DownRate == 0 {
			stalledCount++
		}
	}

	c.log.Debug().
		Str("category", category).
		Int("stalledCount", stalledCount).
		Msg("counted stalled torrents")

	return stalledCount, nil
}

func (c *RTorrentClient) Close() error {
	return nil
}
