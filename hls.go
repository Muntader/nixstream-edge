package main

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"log"
	"strings"
)

// KeyInfo describes AES-128 key material found in a media playlist.
type KeyInfo struct {
	Method string
	IV     []byte
	HasIV  bool
}

// parsePlaylistData transforms the playlist, extracts key info, and builds segment sequence map in one pass.
func parsePlaylistData(data []byte) (transformed []byte, key KeyInfo, segmentSeq map[string]int) {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 1024*1024)

	var b strings.Builder
	keyCount := 0
	mediaSeq := 0
	seqSet := false
	segIdx := 0
	segmentSeq = make(map[string]int)

	for scanner.Scan() {
		line := scanner.Text()
		trim := strings.TrimSpace(line)
		if strings.HasPrefix(trim, "#EXT-X-MEDIA-SEQUENCE:") {
			var n int
			_, _ = parseMediaSequence(trim, &n)
			mediaSeq = n
			seqSet = true
		}
		if strings.HasPrefix(trim, "#EXT-X-KEY:") {
			keyCount++
			if key.Method == "" {
				key = parseKeyLine(trim)
			} else if keyCount == 2 {
				log.Printf("hls: playlist has multiple EXT-X-KEY tags; only the first key/IV is used (key rotation unsupported)")
			}
			continue
		}
		if trim != "" && !strings.HasPrefix(trim, "#") {
			base := trim
			if i := strings.IndexByte(base, '?'); i >= 0 {
				base = base[:i]
			}
			segName := base
			if j := strings.LastIndexByte(base, '/'); j >= 0 {
				segName = base[j+1:]
			}
			if segName != "" {
				seq := mediaSeq + segIdx
				segmentSeq[segName] = seq
				segmentSeq[base] = seq
			}
			segIdx++
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	if !seqSet {
		mediaSeq = 0
	}
	_ = mediaSeq
	return []byte(b.String()), key, segmentSeq
}

func transformPlaylist(data []byte) (out []byte, key KeyInfo) {
	out, key, _ = parsePlaylistData(data)
	return out, key
}

func parseKeyLine(line string) KeyInfo {
	info := KeyInfo{}
	body := strings.TrimPrefix(line, "#EXT-X-KEY:")
	for _, part := range splitAttrs(body) {
		kv := strings.SplitN(part, "=", 2)
		if len(kv) != 2 {
			continue
		}
		k := strings.ToUpper(strings.TrimSpace(kv[0]))
		v := strings.TrimSpace(kv[1])
		v = strings.Trim(v, `"`)
		switch k {
		case "METHOD":
			info.Method = v
		case "IV":
			v = strings.TrimPrefix(strings.ToLower(v), "0x")
			if raw, err := hex.DecodeString(v); err == nil && len(raw) == 16 {
				info.IV = raw
				info.HasIV = true
			}
		}
	}
	return info
}

func splitAttrs(s string) []string {
	var parts []string
	var cur strings.Builder
	inQuote := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c == '"':
			inQuote = !inQuote
			cur.WriteByte(c)
		case c == ',' && !inQuote:
			parts = append(parts, cur.String())
			cur.Reset()
		default:
			cur.WriteByte(c)
		}
	}
	if cur.Len() > 0 {
		parts = append(parts, cur.String())
	}
	return parts
}

func segmentIndex(playlist []byte, segmentName string, segmentSeq map[string]int) (int, int, bool) {
	if segmentSeq != nil {
		if seq, ok := segmentSeq[segmentName]; ok {
			return seq, seq, true
		}
	}
	seq := mediaSequence(playlist)
	scanner := bufio.NewScanner(bytes.NewReader(playlist))
	idx := 0
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		base := line
		if i := strings.IndexByte(base, '?'); i >= 0 {
			base = base[:i]
		}
		if strings.HasSuffix(base, segmentName) || base == segmentName || strings.HasSuffix(base, "/"+segmentName) {
			return seq + idx, seq, true
		}
		idx++
	}
	return 0, seq, false
}

func mediaSequence(data []byte) int {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "#EXT-X-MEDIA-SEQUENCE:") {
			var n int
			_, _ = parseMediaSequence(line, &n)
			return n
		}
	}
	return 0
}

func parseMediaSequence(s string, a *int) (int, error) {
	const prefix = "#EXT-X-MEDIA-SEQUENCE:"
	if !strings.HasPrefix(s, prefix) {
		return 0, nil
	}
	n := 0
	for _, c := range s[len(prefix):] {
		if c < '0' || c > '9' {
			break
		}
		n = n*10 + int(c-'0')
	}
	*a = n
	return 1, nil
}

func sequenceIV(seq int) []byte {
	iv := make([]byte, 16)
	u := uint64(seq)
	iv[8] = byte(u >> 56)
	iv[9] = byte(u >> 48)
	iv[10] = byte(u >> 40)
	iv[11] = byte(u >> 32)
	iv[12] = byte(u >> 24)
	iv[13] = byte(u >> 16)
	iv[14] = byte(u >> 8)
	iv[15] = byte(u)
	return iv
}
