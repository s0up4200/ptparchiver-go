// Package client provides torrent client implementations
package client

import (
	"context"
	"fmt"
	"strings"

	qbittorrent "github.com/autobrr/go-qbittorrent"
	"github.com/rs/zerolog"

	"github.com/s0up4200/ptparchiver-go/internal/config"
)

type QBitClient struct {
	client *qbittorrent.Client
	log    zerolog.Logger
}

func NewQBitClient(ctx context.Context, cfg config.QBitConfig, logger zerolog.Logger) (*QBitClient, error) {
	qb := qbittorrent.NewClient(qbittorrent.Config{
		Host:      cfg.URL,
		Username:  cfg.Username,
		Password:  cfg.Password,
		BasicUser: cfg.BasicUser,
		BasicPass: cfg.BasicPass,
	})
	if err := qb.LoginCtx(ctx); err != nil {
		logger.Error().Err(err).Str("url", cfg.URL).Msg("failed to login to qbittorrent")
		return nil, fmt.Errorf("failed to login to qbittorrent: %w", err)
	}

	logger.Debug().Str("url", cfg.URL).Msg("connected to qbittorrent")
	return &QBitClient{client: qb, log: logger}, nil
}

func (c *QBitClient) AddTorrent(ctx context.Context, torrentData []byte, name string, opts AddOptions) error {
	c.log.Debug().
		Str("name", name).
		Interface("options", opts).
		Msg("adding torrent to qbittorrent")

	qbtOpts := &qbittorrent.TorrentAddOptions{
		Paused:   opts.Paused,
		Category: opts.Category,
		Tags:     qbitTags(opts.Tags),
	}

	res, err := c.client.AddTorrentFromMemoryCtx(ctx, torrentData, qbtOpts.Prepare())
	if err != nil {
		return err
	}
	if res != nil && res.FailureCount > 0 {
		return fmt.Errorf("qbittorrent failed to add %d torrent(s)", res.FailureCount)
	}
	return nil
}

func qbitTags(tags []string) string {
	kept := make([]string, 0, len(tags))
	for _, tag := range tags {
		if trimmed := strings.TrimSpace(tag); trimmed != "" {
			kept = append(kept, trimmed)
		}
	}
	return strings.Join(kept, ",")
}

func (c *QBitClient) GetFreeSpace(ctx context.Context) (uint64, error) {
	data, err := c.client.SyncMainDataCtx(ctx, 0)
	if err != nil {
		return 0, fmt.Errorf("failed to get free space from qbittorrent: %w", err)
	}
	space := data.ServerState.FreeSpaceOnDisk
	if space < 0 {
		return 0, fmt.Errorf("qbittorrent reported negative free space %d", space)
	}
	for _, torrent := range data.Torrents {
		space -= max(torrent.AmountLeft, 0)
	}
	return uint64(max(space, 0)), nil
}

func (c *QBitClient) CountStalledTorrents(ctx context.Context, category string) (int, error) {
	torrents, err := c.client.GetTorrentsCtx(ctx, qbittorrent.TorrentFilterOptions{
		Category: category,
	})
	if err != nil {
		c.log.Error().Err(err).Str("category", category).Msg("failed to get torrents")
		return 0, fmt.Errorf("failed to get torrents: %w", err)
	}

	stalledCount := 0
	for _, t := range torrents {
		if t.State == qbittorrent.TorrentStateStalledDl {
			stalledCount++
		}
	}

	c.log.Debug().
		Str("category", category).
		Int("stalledCount", stalledCount).
		Msg("counted stalled torrents")

	return stalledCount, nil
}

func (c *QBitClient) Close() error {
	return nil
}
