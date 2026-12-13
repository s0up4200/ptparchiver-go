package rig_test

import (
	"bytes"
	"crypto/sha1"
	"encoding/hex"
	"net/url"
	"strings"
	"testing"

	"github.com/zeebo/bencode"

	"github.com/s0up4200/ptparchiver-go/internal/rig"
)

type decodedTorrent struct {
	Announce     string             `bencode:"announce"`
	AnnounceList [][]string         `bencode:"announce-list"`
	Info         bencode.RawMessage `bencode:"info"`
}

type decodedInfo struct {
	Name        string `bencode:"name"`
	Length      int64  `bencode:"length"`
	PieceLength int64  `bencode:"piece length"`
	Pieces      string `bencode:"pieces"`
	Private     int    `bencode:"private"`
}

func decodeTorrent(t *testing.T, torrent rig.Torrent) (decodedTorrent, decodedInfo) {
	t.Helper()
	var meta decodedTorrent
	if err := bencode.DecodeBytes(torrent.Data, &meta); err != nil {
		t.Fatalf("decode torrent: %v", err)
	}
	var info decodedInfo
	if err := bencode.DecodeBytes(meta.Info, &info); err != nil {
		t.Fatalf("decode info: %v", err)
	}
	return meta, info
}

func TestSyntheticTorrentsArePrivateWithOneInvalidTracker(t *testing.T) {
	payload, err := rig.PayloadTorrent("Payload.Film", 40_000)
	if err != nil {
		t.Fatalf("PayloadTorrent: %v", err)
	}
	declared, err := rig.DeclaredTorrent("Declared.Film", 40<<20)
	if err != nil {
		t.Fatalf("DeclaredTorrent: %v", err)
	}

	for _, torrent := range []rig.Torrent{payload, declared} {
		t.Run(torrent.Name, func(t *testing.T) {
			meta, info := decodeTorrent(t, torrent)
			if info.Private != 1 {
				t.Errorf("private = %d, want 1", info.Private)
			}
			tracker, err := url.Parse(meta.Announce)
			if err != nil || !strings.HasSuffix(tracker.Hostname(), ".invalid") {
				t.Errorf("announce = %q, want a host under .invalid", meta.Announce)
			}
			if len(meta.AnnounceList) != 0 {
				t.Errorf("announce-list = %v, want none", meta.AnnounceList)
			}
			if info.Name != torrent.Name || info.Length != torrent.Size {
				t.Errorf("info holds %q with %d bytes, want %q with %d", info.Name, info.Length, torrent.Name, torrent.Size)
			}
			sum := sha1.Sum(meta.Info)
			if got := hex.EncodeToString(sum[:]); got != torrent.InfoHash {
				t.Errorf("InfoHash = %s, want %s", torrent.InfoHash, got)
			}
			wantPieces := (info.Length + info.PieceLength - 1) / info.PieceLength
			if int64(len(info.Pieces)) != wantPieces*sha1.Size {
				t.Errorf("pieces hold %d bytes, want %d pieces", len(info.Pieces), wantPieces)
			}
		})
	}
}

func TestPayloadTorrentHashesItsPayload(t *testing.T) {
	torrent, err := rig.PayloadTorrent("Payload.Film", 40_000)
	if err != nil {
		t.Fatalf("PayloadTorrent: %v", err)
	}
	_, info := decodeTorrent(t, torrent)
	if int64(len(torrent.Payload)) != torrent.Size {
		t.Fatalf("payload holds %d bytes, want %d", len(torrent.Payload), torrent.Size)
	}

	var pieces []byte
	for start := int64(0); start < torrent.Size; start += info.PieceLength {
		sum := sha1.Sum(torrent.Payload[start:min(start+info.PieceLength, torrent.Size)])
		pieces = append(pieces, sum[:]...)
	}
	if !bytes.Equal(pieces, []byte(info.Pieces)) {
		t.Error("piece hashes do not match the payload")
	}
}

func TestSyntheticTorrentsDifferByName(t *testing.T) {
	first, err := rig.DeclaredTorrent("First.Film", 1<<20)
	if err != nil {
		t.Fatalf("DeclaredTorrent: %v", err)
	}
	second, err := rig.DeclaredTorrent("Second.Film", 1<<20)
	if err != nil {
		t.Fatalf("DeclaredTorrent: %v", err)
	}
	again, err := rig.DeclaredTorrent("First.Film", 1<<20)
	if err != nil {
		t.Fatalf("DeclaredTorrent: %v", err)
	}
	if first.InfoHash == second.InfoHash {
		t.Error("two names share one info hash")
	}
	if !bytes.Equal(first.Data, again.Data) {
		t.Error("one name gave two different torrents")
	}
}

func TestSyntheticTorrentsRefuseSizesOverTheLimits(t *testing.T) {
	if _, err := rig.PayloadTorrent("Film", rig.MaxPayloadSize); err != nil {
		t.Errorf("payload at the limit: %v", err)
	}
	if _, err := rig.PayloadTorrent("Film", rig.MaxPayloadSize+1); err == nil {
		t.Error("payload over 1 MiB was accepted")
	}
	if _, err := rig.DeclaredTorrent("Film", rig.MaxDeclaredSize); err != nil {
		t.Errorf("declared size at the limit: %v", err)
	}
	if _, err := rig.DeclaredTorrent("Film", rig.MaxDeclaredSize+1); err == nil {
		t.Error("declared size over 64 MiB was accepted")
	}
	if _, err := rig.DeclaredTorrent(" ", 1); err == nil {
		t.Error("blank name was accepted")
	}
}
