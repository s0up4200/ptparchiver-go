package rig

import (
	"crypto/sha1"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"math/rand/v2"
	"strings"

	"github.com/zeebo/bencode"
)

const (
	MaxPayloadSize  = 1 << 20
	MaxDeclaredSize = 64 << 20

	trackerURL          = "http://tracker.rig.invalid/announce"
	payloadPieceLength  = 16 << 10
	declaredPieceLength = 1 << 20
)

type Torrent struct {
	Name     string
	Size     int64
	InfoHash string
	Data     []byte
	Payload  []byte
}

func PayloadTorrent(name string, size int) (Torrent, error) {
	if size < 1 || size > MaxPayloadSize {
		return Torrent{}, fmt.Errorf("payload of %d bytes is outside 1..%d", size, MaxPayloadSize)
	}
	payload := seededBytes(name, "payload", size)
	pieces := make([]byte, 0, sha1.Size*((size+payloadPieceLength-1)/payloadPieceLength))
	for start := 0; start < size; start += payloadPieceLength {
		sum := sha1.Sum(payload[start:min(start+payloadPieceLength, size)])
		pieces = append(pieces, sum[:]...)
	}

	torrent, err := buildTorrent(name, int64(size), payloadPieceLength, pieces)
	torrent.Payload = payload
	return torrent, err
}

func DeclaredTorrent(name string, size int64) (Torrent, error) {
	if size < 1 || size > MaxDeclaredSize {
		return Torrent{}, fmt.Errorf("declared size of %d bytes is outside 1..%d", size, MaxDeclaredSize)
	}
	pieceCount := int((size + declaredPieceLength - 1) / declaredPieceLength)
	return buildTorrent(name, size, declaredPieceLength, seededBytes(name, "pieces", sha1.Size*pieceCount))
}

func buildTorrent(name string, size int64, pieceLength int, pieces []byte) (Torrent, error) {
	if strings.TrimSpace(name) == "" {
		return Torrent{}, fmt.Errorf("torrent needs a name")
	}
	info, err := bencode.EncodeBytes(map[string]any{
		"length":       size,
		"name":         name,
		"piece length": pieceLength,
		"pieces":       string(pieces),
		"private":      1,
	})
	if err != nil {
		return Torrent{}, fmt.Errorf("encode info: %w", err)
	}
	data, err := bencode.EncodeBytes(map[string]any{
		"announce": trackerURL,
		"info":     bencode.RawMessage(info),
	})
	if err != nil {
		return Torrent{}, fmt.Errorf("encode torrent: %w", err)
	}

	hash := sha1.Sum(info)
	return Torrent{
		Name:     name,
		Size:     size,
		InfoHash: hex.EncodeToString(hash[:]),
		Data:     data,
	}, nil
}

func seededBytes(name, purpose string, n int) []byte {
	out := make([]byte, n)
	rand.NewChaCha8(sha256.Sum256([]byte(purpose + "\x00" + name))).Read(out)
	return out
}
