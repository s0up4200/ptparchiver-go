package client

import (
	"context"
	"io"
)

type AddOptions struct {
	Category  string
	Tags      []string
	Paused    bool
	TorrentID string
}

type TorrentClient interface {
	AddTorrent(ctx context.Context, torrentData []byte, name string, opts AddOptions) error
	io.Closer
}

type StalledCounter interface {
	CountStalledTorrents(ctx context.Context, category string) (int, error)
}

type FreeSpaceReporter interface {
	GetFreeSpace(ctx context.Context) (uint64, error)
}
