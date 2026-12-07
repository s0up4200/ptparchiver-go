package client

type AddOptions struct {
	Category  string
	Tags      []string
	Paused    bool
	TorrentID string
}

type TorrentClient interface {
	AddTorrent(torrentData []byte, name string, opts AddOptions) error
	CountStalledTorrents(category string) (int, error)
}

type FreeSpaceReporter interface {
	GetFreeSpace() (uint64, error)
}
