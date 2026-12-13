package client

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"time"

	"github.com/autobrr/go-deluge"

	"github.com/s0up4200/ptparchiver-go/internal/config"
)

type delugeRPC interface {
	Connect(context.Context) error
	AddTorrentFile(ctx context.Context, filename, contents string, options *deluge.Options) (string, error)
	GetFreeSpace(ctx context.Context, path string) (int64, error)
	TorrentsStatus(ctx context.Context, state deluge.TorrentState, hashes []string) (map[string]*deluge.TorrentStatus, error)
	LabelPlugin(ctx context.Context) (*deluge.LabelPlugin, error)
	Close() error
}

type DelugeClient struct {
	client delugeRPC
}

func NewDelugeClient(ctx context.Context, cfg config.DelugeConfig) (*DelugeClient, error) {
	settings := deluge.Settings{
		Hostname:         cfg.Host,
		Port:             uint(cfg.Port),
		Login:            cfg.Username,
		Password:         cfg.Password,
		ReadWriteTimeout: time.Second * 30,
	}

	rpc, err := connectDeluge(ctx, deluge.NewV2(settings), deluge.NewV1(settings))
	if err != nil {
		return nil, err
	}
	return &DelugeClient{client: rpc}, nil
}

func connectDeluge(ctx context.Context, v2, v1 delugeRPC) (delugeRPC, error) {
	v2Err := v2.Connect(ctx)
	if v2Err == nil {
		return v2, nil
	}
	_ = v2.Close()

	if v1Err := v1.Connect(ctx); v1Err != nil {
		_ = v1.Close()
		return nil, fmt.Errorf("failed to connect to deluge: v2 protocol: %w; v1 protocol: %w", v2Err, v1Err)
	}
	return v1, nil
}

func (c *DelugeClient) AddTorrent(ctx context.Context, torrentData []byte, name string, opts AddOptions) error {
	fileContentBase64 := base64.StdEncoding.EncodeToString(torrentData)

	options := deluge.Options{}
	if opts.Paused {
		options.AddPaused = new(true)
	}

	hash, err := c.client.AddTorrentFile(ctx, name, fileContentBase64, &options)
	if err != nil {
		return fmt.Errorf("failed to add torrent: %w", err)
	}
	if hash == "" {
		return errors.New("deluge did not add the torrent: it answered without a torrent hash, as it does for a torrent that it already has")
	}

	if opts.Category != "" {
		labelPlugin, err := c.client.LabelPlugin(ctx)
		if err != nil {
			return fmt.Errorf("torrent added to deluge, but getting the label plugin failed: %w", err)
		}

		if labelPlugin != nil {
			if err := delugeSetOrCreateTorrentLabel(ctx, labelPlugin, name, hash, opts.Category); err != nil {
				return fmt.Errorf("torrent added to deluge, but setting label %q failed: %w", opts.Category, err)
			}
		}
	}

	return nil
}

func delugeSetOrCreateTorrentLabel(ctx context.Context, plugin *deluge.LabelPlugin, clientName string, hash string, label string) error {
	err := plugin.SetTorrentLabel(ctx, hash, label)
	if err != nil {
		var rpcErr deluge.RPCError
		if errors.As(err, &rpcErr) && rpcErr.ExceptionMessage == "Unknown Label" {
			if addErr := plugin.AddLabel(ctx, label); addErr != nil {
				return fmt.Errorf("could not add label: %s on client: %s: %w", label, clientName, addErr)
			}

			if err = plugin.SetTorrentLabel(ctx, hash, label); err != nil {
				return fmt.Errorf("could not set label: %s on client: %s: %w", label, clientName, err)
			}
		} else {
			return fmt.Errorf("could not set label: %s on client: %s: %w", label, clientName, err)
		}
	}

	return nil
}

func (c *DelugeClient) GetFreeSpace(ctx context.Context) (uint64, error) {
	freeSpace, err := c.client.GetFreeSpace(ctx, "")
	if err != nil {
		return 0, fmt.Errorf("failed to get free space: %w", err)
	}
	if freeSpace < 0 {
		return 0, fmt.Errorf("deluge reported negative free space %d", freeSpace)
	}

	statuses, err := c.client.TorrentsStatus(ctx, deluge.StateUnspecified, nil)
	if err != nil {
		return 0, fmt.Errorf("failed to get the torrents that still download: %w", err)
	}
	for _, status := range statuses {
		freeSpace -= max(status.TotalSize-status.TotalDone, 0)
	}

	return uint64(max(freeSpace, 0)), nil
}

func (c *DelugeClient) Close() error {
	if c == nil || c.client == nil {
		return nil
	}
	return c.client.Close()
}
