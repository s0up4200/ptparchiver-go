package client

import (
	"context"
	"fmt"

	"github.com/rs/zerolog"

	"github.com/s0up4200/ptparchiver-go/internal/config"
)

type Opener struct {
	log zerolog.Logger
}

func NewOpener(logger zerolog.Logger) *Opener {
	return &Opener{log: logger}
}

func (o *Opener) Open(ctx context.Context, target config.Target) (TorrentClient, error) {
	switch target := target.(type) {
	case config.WatchDirTarget:
		wd, err := NewWatchDirClient(target.Path, o.log)
		if err != nil {
			return nil, fmt.Errorf("failed to create watch directory client: %w", err)
		}
		return wd, nil
	case config.QBittorrentTarget:
		qb, err := NewQBitClient(ctx, target, o.log)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize qbittorrent client %s: %w", target.Name, err)
		}
		return qb, nil
	case config.RTorrentTarget:
		rt, err := NewRTorrentClient(ctx, target, o.log)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize rtorrent client %s: %w", target.Name, err)
		}
		return rt, nil
	case config.DelugeTarget:
		dc, err := NewDelugeClient(ctx, target)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize deluge client %s: %w", target.Name, err)
		}
		return dc, nil
	default:
		return nil, fmt.Errorf("no torrent client for the container target %T", target)
	}
}
