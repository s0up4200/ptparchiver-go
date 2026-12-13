package client

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/autobrr/go-deluge"
)

type fakeDelugeRPC struct {
	freeSpace    int64
	freeSpaceErr error
	statuses     map[string]*deluge.TorrentStatus
	statusErr    error
	addHash      string
	labelErr     error
	closeErr     error
	closeCalls   int
}

func (f *fakeDelugeRPC) Connect(context.Context) error { return nil }

func (f *fakeDelugeRPC) AddTorrentFile(context.Context, string, string, *deluge.Options) (string, error) {
	return f.addHash, nil
}

func (f *fakeDelugeRPC) GetFreeSpace(context.Context, string) (int64, error) {
	return f.freeSpace, f.freeSpaceErr
}

func (f *fakeDelugeRPC) TorrentsStatus(context.Context, deluge.TorrentState, []string) (map[string]*deluge.TorrentStatus, error) {
	return f.statuses, f.statusErr
}

func (f *fakeDelugeRPC) Close() error {
	f.closeCalls++
	return f.closeErr
}

func (f *fakeDelugeRPC) LabelPlugin(context.Context) (*deluge.LabelPlugin, error) {
	return nil, f.labelErr
}

func TestDelugeAddTorrentLabelFailureSaysTorrentWasAdded(t *testing.T) {
	dc := &DelugeClient{client: &fakeDelugeRPC{addHash: "abc", labelErr: errors.New("rpc timeout")}}
	err := dc.AddTorrent(t.Context(), []byte("d4:infod4:name1:aee"), "a", AddOptions{Category: "ptp-archive"})
	if err == nil || !strings.Contains(err.Error(), "torrent added to deluge") {
		t.Fatalf("AddTorrent error = %v, want it to say the torrent was added", err)
	}
}

func TestDelugeGetFreeSpace(t *testing.T) {
	tests := []struct {
		name    string
		rpc     fakeDelugeRPC
		want    uint64
		wantErr bool
	}{
		{name: "positive", rpc: fakeDelugeRPC{freeSpace: 3 << 30}, want: 3 << 30},
		{name: "zero is a valid reading", rpc: fakeDelugeRPC{freeSpace: 0}, want: 0},
		{name: "minus one for an invalid path is an error", rpc: fakeDelugeRPC{freeSpace: -1}, wantErr: true},
		{name: "rpc failure is an error", rpc: fakeDelugeRPC{freeSpaceErr: errors.New("rpc down")}, wantErr: true},
		{
			name: "bytes that torrents still have to download are taken off",
			rpc: fakeDelugeRPC{freeSpace: 5 << 30, statuses: map[string]*deluge.TorrentStatus{
				"a": {TotalSize: 2 << 30, TotalDone: 1 << 30},
				"b": {TotalSize: 1 << 30, TotalDone: 1 << 30},
				"c": {TotalSize: 2 << 30},
			}},
			want: 2 << 30,
		},
		{
			name: "more left to download than is free leaves nothing",
			rpc:  fakeDelugeRPC{freeSpace: 1 << 30, statuses: map[string]*deluge.TorrentStatus{"a": {TotalSize: 2 << 30}}},
			want: 0,
		},
		{name: "torrent list failure is an error", rpc: fakeDelugeRPC{freeSpace: 1 << 30, statusErr: errors.New("rpc down")}, wantErr: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			dc := &DelugeClient{client: &tt.rpc}
			got, err := dc.GetFreeSpace(t.Context())
			if tt.wantErr {
				if err == nil {
					t.Fatalf("GetFreeSpace = %d, nil; want error", got)
				}
				return
			}
			if err != nil {
				t.Fatalf("GetFreeSpace: %v", err)
			}
			if got != tt.want {
				t.Errorf("GetFreeSpace = %d, want %d", got, tt.want)
			}
		})
	}
}

func TestDelugeCloseClosesRPCConnection(t *testing.T) {
	closeErr := errors.New("connection reset")
	rpc := &fakeDelugeRPC{closeErr: closeErr}
	dc := &DelugeClient{client: rpc}

	if err := dc.Close(); !errors.Is(err, closeErr) {
		t.Fatalf("Close error = %v, want %v", err, closeErr)
	}
	if rpc.closeCalls != 1 {
		t.Errorf("RPC Close calls = %d, want 1", rpc.closeCalls)
	}
}

func TestDelugeCloseWithoutConnection(t *testing.T) {
	var nilClient *DelugeClient
	if err := nilClient.Close(); err != nil {
		t.Errorf("nil client Close = %v, want nil", err)
	}
	if err := (&DelugeClient{}).Close(); err != nil {
		t.Errorf("unconnected client Close = %v, want nil", err)
	}
}
