package linker

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
)

// Keep the header and package declarations directly readable by tools.
// Only the repetitive lookup tables are packed, after computing the ABI ID.
// A separate struct prevents the inner document from overriding the header.
type hostTables struct {
	Symbols  []string        `json:"symbols"`
	Types    map[string]Type `json:"types"`
	Suspends map[string]bool `json:"suspends"`
}

const maxTableBytes = 128 << 20

// EncodeHost preserves the ordinary representation for small tables and
// tables larger than the decoder's bounded expansion limit.
func (c Contract) EncodeHost() ([]byte, error) {
	tables, err := json.Marshal(hostTables{c.Symbols, c.Types, c.Suspends})
	if err != nil {
		return nil, err
	}
	if len(tables) >= 64<<10 && len(tables) <= maxTableBytes {
		var buf bytes.Buffer
		w := gzip.NewWriter(&buf)
		if _, err := w.Write(tables); err != nil {
			return nil, err
		}
		if err := w.Close(); err != nil {
			return nil, err
		}
		if 4*((buf.Len()+2)/3) < len(tables)-64 {
			c.TablesGZIP = buf.Bytes()
			c.Symbols, c.Types, c.Suspends = nil, nil, nil
		}
	}
	return json.Marshal(c)
}

func (c *Contract) expandTables() error {
	if c.TablesGZIP == nil {
		return nil
	}
	if c.Kind != Host || len(c.Packages) == 0 || c.Symbols != nil || c.Types != nil || c.Suspends != nil {
		return fmt.Errorf("unexpected packed tables")
	}
	r, err := gzip.NewReader(bytes.NewReader(c.TablesGZIP))
	if err != nil {
		return err
	}
	defer r.Close()
	raw, err := io.ReadAll(io.LimitReader(r, maxTableBytes+1))
	if err != nil {
		return err
	}
	if len(raw) > maxTableBytes {
		return fmt.Errorf("link tables exceed size limit")
	}
	var tables hostTables
	if err := json.Unmarshal(raw, &tables); err != nil {
		return err
	}
	c.Symbols, c.Types, c.Suspends = tables.Symbols, tables.Types, tables.Suspends
	c.TablesGZIP = nil
	return nil
}
