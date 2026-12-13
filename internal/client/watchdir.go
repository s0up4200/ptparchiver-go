package client

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/rs/zerolog"
)

const (
	maxWatchNameBytes = 200
	maxWatchIDBytes   = 40
)

type WatchDirClient struct {
	watchDir string
	link     func(root *os.Root, oldname, newname string) error
	log      zerolog.Logger
}

func NewWatchDirClient(watchDir string, logger zerolog.Logger) (*WatchDirClient, error) {
	if err := os.MkdirAll(watchDir, 0755); err != nil {
		logger.Error().Err(err).Str("watchDir", watchDir).Msg("failed to create watch directory")
		return nil, fmt.Errorf("failed to create watch directory: %w", err)
	}

	logger.Debug().Str("watchDir", watchDir).Msg("created watch directory client")
	return &WatchDirClient{
		watchDir: watchDir,
		link:     (*os.Root).Link,
		log:      logger,
	}, nil
}

func (c *WatchDirClient) AddTorrent(ctx context.Context, torrentData []byte, name string, opts AddOptions) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	fileName, err := watchFileName(name, opts.TorrentID)
	if err != nil {
		return err
	}

	root, err := os.OpenRoot(c.watchDir)
	if err != nil {
		return fmt.Errorf("open watch directory: %w", err)
	}
	defer root.Close()

	tmpName := ".ptparchiver-" + rand.Text() + ".tmp"
	f, err := root.OpenFile(tmpName, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if err != nil {
		return fmt.Errorf("create temporary torrent file: %w", err)
	}
	defer func() {
		if err := root.Remove(tmpName); err != nil && !errors.Is(err, fs.ErrNotExist) {
			c.log.Warn().Err(err).Str("watchDir", c.watchDir).Str("file", tmpName).Msg("failed to remove temporary torrent file")
		}
	}()

	_, err = f.Write(torrentData)
	if err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return fmt.Errorf("write temporary torrent file: %w", err)
	}

	if err := c.publishNoReplace(root, tmpName, fileName); err != nil {
		return fmt.Errorf("save %s to watch directory %s: %w", fileName, c.watchDir, err)
	}

	c.log.Info().
		Str("path", filepath.Join(c.watchDir, fileName)).
		Str("torrentID", opts.TorrentID).
		Msg("saved torrent file to watch directory")

	return nil
}

func (c *WatchDirClient) publishNoReplace(root *os.Root, tmpName, fileName string) error {
	err := c.link(root, tmpName, fileName)
	if err == nil || errors.Is(err, fs.ErrExist) {
		return err
	}

	c.log.Debug().Err(err).Str("watchDir", c.watchDir).Msg("hard link failed, falling back to rename")

	_, statErr := root.Lstat(fileName)
	if statErr == nil {
		return fmt.Errorf("%s: %w", fileName, fs.ErrExist)
	}
	if !errors.Is(statErr, fs.ErrNotExist) {
		return statErr
	}
	return root.Rename(tmpName, fileName)
}

func watchFileName(name, torrentID string) (string, error) {
	id := sanitizeFileNamePart(torrentID, maxWatchIDBytes)
	if id == "" {
		return "", fmt.Errorf("watch directory needs a torrent ID, got %q", torrentID)
	}

	base := sanitizeFileNamePart(name, maxWatchNameBytes)
	if base == "" {
		base = "torrent"
	}

	fileName := base + "." + id + ".torrent"
	if !filepath.IsLocal(fileName) {
		fileName = "_" + fileName
	}
	return fileName, nil
}

func sanitizeFileNamePart(s string, maxBytes int) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r == utf8.RuneError, unicode.IsControl(r), strings.ContainsRune(`/\:*?"<>|`, r):
			b.WriteByte('_')
		default:
			b.WriteRune(r)
		}
	}

	out := b.String()
	for strings.Contains(out, "..") {
		out = strings.ReplaceAll(out, "..", ".")
	}
	out = strings.Trim(out, ". ")
	if len(out) > maxBytes {
		cut := maxBytes
		for cut > 0 && !utf8.RuneStart(out[cut]) {
			cut--
		}
		out = strings.Trim(out[:cut], ". ")
	}
	return out
}

func (c *WatchDirClient) Close() error {
	return nil
}
