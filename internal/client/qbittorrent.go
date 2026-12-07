// Package client provides torrent client implementations
package client

import (
	"fmt"
	"strings"

	qbittorrent "github.com/autobrr/go-qbittorrent"
	"github.com/rs/zerolog/log"
)

type QBitClient struct {
	client *qbittorrent.Client
}

func NewQBitClient(url, username, password, basicUser, basicPass string) (*QBitClient, error) {
	qbConfig := qbittorrent.Config{
		Host:      url,
		Username:  username,
		Password:  password,
		BasicUser: basicUser,
		BasicPass: basicPass,
	}

	qb := qbittorrent.NewClient(qbConfig)
	if err := qb.Login(); err != nil {
		log.Error().Err(err).Str("url", url).Msg("failed to login to qbittorrent")
		return nil, fmt.Errorf("failed to login to qbittorrent: %w", err)
	}

	log.Debug().Str("url", url).Msg("connected to qbittorrent")
	return &QBitClient{
		client: qb,
	}, nil
}

func (c *QBitClient) AddTorrent(torrentData []byte, name string, opts AddOptions) error {
	log.Debug().
		Str("name", name).
		Interface("options", opts).
		Msg("adding torrent to qbittorrent")

	qbtOpts := &qbittorrent.TorrentAddOptions{
		Paused:   opts.Paused,
		Category: opts.Category,
		Tags:     qbitTags(opts.Tags),
	}

	res, err := c.client.AddTorrentFromMemory(torrentData, qbtOpts.Prepare())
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

func (c *QBitClient) GetFreeSpace() (uint64, error) {
	space, err := c.client.GetFreeSpaceOnDisk()
	if err != nil {
		return 0, fmt.Errorf("failed to get free space from qbittorrent: %w", err)
	}
	if space < 0 {
		return 0, fmt.Errorf("qbittorrent reported negative free space %d", space)
	}
	return uint64(space), nil
}

func (c *QBitClient) CountStalledTorrents(category string) (int, error) {
	torrents, err := c.client.GetTorrents(qbittorrent.TorrentFilterOptions{
		Category: category,
	})
	if err != nil {
		log.Error().Err(err).Str("category", category).Msg("failed to get torrents")
		return 0, fmt.Errorf("failed to get torrents: %w", err)
	}

	stalledCount := 0
	for _, t := range torrents {
		if t.State == qbittorrent.TorrentStateStalledDl {
			stalledCount++
		}
	}

	log.Debug().
		Str("category", category).
		Int("stalledCount", stalledCount).
		Msg("counted stalled torrents")

	return stalledCount, nil
}
