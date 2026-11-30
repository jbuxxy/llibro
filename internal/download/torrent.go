package download

import (
	"crypto/sha1"
	"encoding/hex"
	"errors"
	"net/url"
	"strconv"
	"strings"
)

// InfoHash returns the v1 infohash of a .torrent file: the SHA-1 of the raw
// bencoded "info" dictionary.
func InfoHash(torrent []byte) (string, error) {
	if len(torrent) == 0 || torrent[0] != 'd' {
		return "", errors.New("not a torrent file")
	}
	i := 1
	for i < len(torrent) && torrent[i] != 'e' {
		key, next, err := bstring(torrent, i)
		if err != nil {
			return "", err
		}
		end, err := bskip(torrent, next)
		if err != nil {
			return "", err
		}
		if key == "info" {
			sum := sha1.Sum(torrent[next:end])
			return hex.EncodeToString(sum[:]), nil
		}
		i = end
	}
	return "", errors.New("torrent has no info dictionary")
}

// bstring reads "<len>:<bytes>" at i.
func bstring(b []byte, i int) (string, int, error) {
	n := 0
	j := i
	for j < len(b) && b[j] >= '0' && b[j] <= '9' {
		n = n*10 + int(b[j]-'0')
		j++
		if n > len(b) {
			return "", 0, errors.New("bad torrent string")
		}
	}
	if j >= len(b) || b[j] != ':' || j == i || j+1+n > len(b) {
		return "", 0, errors.New("bad torrent string")
	}
	return string(b[j+1 : j+1+n]), j + 1 + n, nil
}

// bskip returns the index just past the bencoded value at i.
func bskip(b []byte, i int) (int, error) {
	if i >= len(b) {
		return 0, errors.New("truncated torrent")
	}
	switch c := b[i]; {
	case c == 'i':
		end := strings.IndexByte(string(b[i:]), 'e')
		if end < 0 {
			return 0, errors.New("bad torrent integer")
		}
		return i + end + 1, nil
	case c == 'l' || c == 'd':
		i++
		for i < len(b) && b[i] != 'e' {
			var err error
			if i, err = bskip(b, i); err != nil {
				return 0, err
			}
		}
		if i >= len(b) {
			return 0, errors.New("truncated torrent")
		}
		return i + 1, nil
	case c >= '0' && c <= '9':
		_, next, err := bstring(b, i)
		return next, err
	}
	return 0, errors.New("bad torrent value")
}

// MagnetHash reads the btih infohash from a magnet link (hex or base32).
func MagnetHash(magnet string) string {
	u, err := url.Parse(magnet)
	if err != nil {
		return ""
	}
	for _, xt := range u.Query()["xt"] {
		h, ok := strings.CutPrefix(strings.ToLower(xt), "urn:btih:")
		if !ok {
			continue
		}
		if len(h) == 40 {
			return h
		}
		if len(h) == 32 {
			if raw, err := base32Decode(strings.ToUpper(h)); err == nil && len(raw) == 20 {
				return hex.EncodeToString(raw)
			}
		}
	}
	return ""
}

func base32Decode(s string) ([]byte, error) {
	const alpha = "ABCDEFGHIJKLMNOPQRSTUVWXYZ234567"
	var out []byte
	var buf, bits uint
	for _, r := range s {
		v := strings.IndexRune(alpha, r)
		if v < 0 {
			return nil, errors.New("bad base32")
		}
		buf = buf<<5 | uint(v)
		bits += 5
		if bits >= 8 {
			out = append(out, byte(buf>>(bits-8)))
			bits -= 8
		}
	}
	return out, nil
}

// TorrentSize is the total size of a torrent's files: info.length for one
// file, or the sum of info.files[].length.
func TorrentSize(torrent []byte) (int64, error) {
	info, err := dictValue(torrent, 0, "info")
	if err != nil {
		return 0, err
	}
	if v, err := dictValue(torrent, info, "length"); err == nil {
		return bint(torrent, v)
	}
	files, err := dictValue(torrent, info, "files")
	if err != nil || files >= len(torrent) || torrent[files] != 'l' {
		return 0, errors.New("torrent lists no files")
	}
	var total int64
	for i := files + 1; i < len(torrent) && torrent[i] != 'e'; {
		end, err := bskip(torrent, i)
		if err != nil {
			return 0, err
		}
		if v, err := dictValue(torrent, i, "length"); err == nil {
			n, err := bint(torrent, v)
			if err != nil {
				return 0, err
			}
			total += n
		}
		i = end
	}
	return total, nil
}

// dictValue returns where key's value starts in the dictionary at i.
func dictValue(b []byte, i int, key string) (int, error) {
	if i >= len(b) || b[i] != 'd' {
		return 0, errors.New("not a dictionary")
	}
	i++
	for i < len(b) && b[i] != 'e' {
		k, next, err := bstring(b, i)
		if err != nil {
			return 0, err
		}
		if k == key {
			return next, nil
		}
		if i, err = bskip(b, next); err != nil {
			return 0, err
		}
	}
	return 0, errors.New("no " + key)
}

// bint reads "i<digits>e" at i.
func bint(b []byte, i int) (int64, error) {
	if i >= len(b) || b[i] != 'i' {
		return 0, errors.New("not an integer")
	}
	end := strings.IndexByte(string(b[i:]), 'e')
	if end < 0 {
		return 0, errors.New("bad torrent integer")
	}
	return strconv.ParseInt(string(b[i+1:i+end]), 10, 64)
}
