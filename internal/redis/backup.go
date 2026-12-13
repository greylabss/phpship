package redis

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"regexp"

	"phpship/internal/store"
)

var prefixRe = regexp.MustCompile(`^[A-Za-z0-9_$]+$`)

// dump holds one key's serialized value and TTL.
type dump struct {
	key  string
	data []byte // DUMP payload
	pttl int64  // ms, -1 = no expiry
}

// Backup streams the tenant's keys to w: DUMP payloads plus TTLs in a
// small framed format. Only the tenant's own prefix is read.
func (m *Manager) Backup(ctx context.Context, svc *store.Service, w io.Writer) error {
	c, err := m.ensure(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	return backupKeys(ctx, c, svc.DBName, w)
}

// backupKeys dumps every key under prefix to w.
func backupKeys(ctx context.Context, c *Client, prefix string, w io.Writer) error {
	keys, err := scanPrefix(ctx, c, prefix)
	if err != nil {
		return err
	}
	bw := bufio.NewWriter(w)
	var tmp [binary.MaxVarintLen64]byte
	bw.Write(tmp[:binary.PutUvarint(tmp[:], uint64(len(keys)))])
	for _, k := range keys {
		d, err := dumpKey(ctx, c, k)
		if err != nil {
			return err
		}
		if d == nil {
			continue // key vanished mid-backup
		}
		bw.Write(tmp[:binary.PutUvarint(tmp[:], uint64(len(d.key)))])
		bw.WriteString(d.key)
		bw.Write(tmp[:binary.PutUvarint(tmp[:], uint64(len(d.data)))])
		bw.Write(d.data)
		bw.Write(tmp[:binary.PutVarint(tmp[:], d.pttl)])
	}
	return bw.Flush()
}

// Restore loads a dump (as produced by Backup). An empty dbName restores
// into the tenant's own prefix; a different name remaps the prefix (for
// scratch restores). Existing keys under the target prefix are replaced.
func (m *Manager) Restore(ctx context.Context, svc *store.Service, dbName string, r io.Reader) error {
	target := dbName
	if target == "" {
		target = svc.DBName
	}
	if !prefixRe.MatchString(target) {
		return fmt.Errorf("bad key prefix %q", target)
	}
	br := bufio.NewReader(r)
	n, err := binary.ReadUvarint(br)
	if err != nil {
		return fmt.Errorf("bad dump: %v", err)
	}
	c, err := m.ensure(ctx)
	if err != nil {
		return err
	}
	defer c.Close()
	return restoreKeys(ctx, c, svc.DBName, target, br, n)
}

// restoreKeys loads n framed dumps, remapping oldPrefix to target when
// they differ.
func restoreKeys(ctx context.Context, c *Client, ownPrefix, target string, br *bufio.Reader, n uint64) error {
	old := ownPrefix + ":"
	for ; n > 0; n-- {
		d, err := readDump(br)
		if err != nil {
			return err
		}
		key := d.key
		if target != ownPrefix {
			if !bytes.HasPrefix([]byte(key), []byte(old)) {
				continue
			}
			key = target + ":" + key[len(old):]
		}
		ttl := d.pttl
		if ttl < 0 {
			ttl = 0 // 0 = persist
		}
		if _, err := c.Do(ctx, "RESTORE", key, fmt.Sprintf("%d", ttl),
			string(d.data), "REPLACE"); err != nil {
			return fmt.Errorf("restore %s: %v", key, err)
		}
	}
	return nil
}

func scanPrefix(ctx context.Context, c *Client, prefix string) ([]string, error) {
	var keys []string
	cursor := "0"
	for {
		v, err := c.Do(ctx, "SCAN", cursor, "MATCH", prefix+":*", "COUNT", "500")
		if err != nil {
			return nil, err
		}
		items, _ := v.([]any)
		if len(items) != 2 {
			return nil, fmt.Errorf("bad SCAN reply")
		}
		list, _ := items[1].([]any)
		for _, k := range list {
			keys = append(keys, str(k))
		}
		cursor = str(items[0])
		if cursor == "0" {
			return keys, nil
		}
	}
}

func dumpKey(ctx context.Context, c *Client, key string) (*dump, error) {
	v, err := c.Do(ctx, "DUMP", key)
	if err != nil {
		return nil, err
	}
	data, _ := v.([]byte)
	if data == nil {
		return nil, nil
	}
	t, err := c.Do(ctx, "PTTL", key)
	if err != nil {
		return nil, err
	}
	pttl, _ := t.(int64)
	return &dump{key: key, data: data, pttl: pttl}, nil
}

func readDump(br *bufio.Reader) (*dump, error) {
	klen, err := binary.ReadUvarint(br)
	if err != nil {
		return nil, fmt.Errorf("bad dump: %v", err)
	}
	key := make([]byte, klen)
	if _, err := io.ReadFull(br, key); err != nil {
		return nil, fmt.Errorf("bad dump: %v", err)
	}
	dlen, err := binary.ReadUvarint(br)
	if err != nil {
		return nil, fmt.Errorf("bad dump: %v", err)
	}
	data := make([]byte, dlen)
	if _, err := io.ReadFull(br, data); err != nil {
		return nil, fmt.Errorf("bad dump: %v", err)
	}
	pttl, err := binary.ReadVarint(br)
	if err != nil {
		return nil, fmt.Errorf("bad dump: %v", err)
	}
	return &dump{key: string(key), data: data, pttl: pttl}, nil
}
