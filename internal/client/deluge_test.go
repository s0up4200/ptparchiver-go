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
	labelCalls   int
	closeErr     error
	closeCalls   int
	connectErr   error
	connectCalls int
}

func (f *fakeDelugeRPC) Connect(context.Context) error {
	f.connectCalls++
	return f.connectErr
}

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
	f.labelCalls++
	return nil, f.labelErr
}

func TestConnectDelugeFallsBackFromV2ToV1(t *testing.T) {
	v2Err := errors.New("v2 handshake refused")
	v1Err := errors.New("v1 login refused")
	tests := []struct {
		name         string
		v2, v1       *fakeDelugeRPC
		wantV1       bool
		wantErrs     []error
		wantV2Closed int
		wantV1Closed int
	}{
		{name: "a v2 daemon is used and v1 is never tried", v2: &fakeDelugeRPC{}, v1: &fakeDelugeRPC{}},
		{name: "a v1 daemon is used and the failed v2 connection is closed",
			v2: &fakeDelugeRPC{connectErr: v2Err}, v1: &fakeDelugeRPC{}, wantV1: true, wantV2Closed: 1},
		{name: "when both fail, both errors are reported and both connections are closed",
			v2: &fakeDelugeRPC{connectErr: v2Err}, v1: &fakeDelugeRPC{connectErr: v1Err},
			wantErrs: []error{v2Err, v1Err}, wantV2Closed: 1, wantV1Closed: 1},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := connectDeluge(t.Context(), tt.v2, tt.v1)

			for _, want := range tt.wantErrs {
				if !errors.Is(err, want) {
					t.Errorf("connectDeluge error = %v, want it to hold %v", err, want)
				}
			}
			if len(tt.wantErrs) == 0 {
				want := delugeRPC(tt.v2)
				if tt.wantV1 {
					want = tt.v1
				}
				if err != nil || got != want {
					t.Fatalf("connectDeluge = %v, %v; want the connected client, nil", got, err)
				}
			}
			if !tt.wantV1 && len(tt.wantErrs) == 0 && tt.v1.connectCalls != 0 {
				t.Errorf("v1 Connect calls = %d, want 0", tt.v1.connectCalls)
			}
			if tt.v2.closeCalls != tt.wantV2Closed || tt.v1.closeCalls != tt.wantV1Closed {
				t.Errorf("Close calls v2 = %d, v1 = %d; want %d, %d", tt.v2.closeCalls, tt.v1.closeCalls, tt.wantV2Closed, tt.wantV1Closed)
			}
		})
	}
}

func TestDelugeAddTorrentWithoutAHashIsAnErrorAndSetsNoLabel(t *testing.T) {
	rpc := &fakeDelugeRPC{}
	dc := &DelugeClient{client: rpc}

	err := dc.AddTorrent(t.Context(), []byte("d4:infod4:name1:aee"), "a", AddOptions{Category: "ptp-archive"})

	if err == nil {
		t.Fatal("AddTorrent error = nil, want an error for a torrent that Deluge did not add")
	}
	if rpc.labelCalls != 0 {
		t.Errorf("label plugin calls = %d, want 0", rpc.labelCalls)
	}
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
