package client

import (
	"context"
	"errors"
	"fmt"

	"github.com/rs/zerolog"

	"github.com/s0up4200/ptparchiver-go/internal/config"
)

type Opener struct {
	cfg *config.Config
	log zerolog.Logger
}

func NewOpener(cfg *config.Config, logger zerolog.Logger) *Opener {
	return &Opener{cfg: cfg, log: logger}
}

func (o *Opener) Open(ctx context.Context, container config.Container) (TorrentClient, error) {
	if container.UsesWatchDir() {
		wd, err := NewWatchDirClient(container.WatchDir, o.log)
		if err != nil {
			return nil, fmt.Errorf("failed to create watch directory client: %w", err)
		}
		return wd, nil
	}

	name := container.EffectiveClient()
	if name == "" {
		return nil, errors.New("container must specify either watchDir or client")
	}

	if qbitConfig, ok := o.cfg.QBitClients[name]; ok {
		qb, err := NewQBitClient(ctx, qbitConfig, o.log)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize qbittorrent client %s: %w", name, err)
		}
		return qb, nil
	}
	if rtorrConfig, ok := o.cfg.RTorrClients[name]; ok {
		rt, err := NewRTorrentClient(ctx, rtorrConfig, o.log)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize rtorrent client %s: %w", name, err)
		}
		return rt, nil
	}
	if delugeConfig, ok := o.cfg.DelugeClients[name]; ok {
		dc, err := NewDelugeClient(ctx, delugeConfig)
		if err != nil {
			return nil, fmt.Errorf("failed to initialize deluge client %s: %w", name, err)
		}
		return dc, nil
	}
	return nil, fmt.Errorf("client %s not found", name)
}
