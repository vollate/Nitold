package lrr

import (
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"unicode/utf8"
)

func validID(s string) bool {
	if len(s) != 40 {
		return false
	}
	var id [20]byte
	_, err := hex.Decode(id[:], []byte(s))
	return err == nil
}

// ParseBackup decodes one archive/category at a time. Service.Preview uses the
// visitor directly so it need not accumulate even the selected fields in RAM.
func ParseBackup(r io.Reader) (Backup, error) {
	b := Backup{Archives: []Archive{}, Categories: []Category{}}
	err := parse(r, MaxBackupBytes, MaxArchives, func(a Archive) error { b.Archives = append(b.Archives, a); return nil }, func(c Category) error { b.Categories = append(b.Categories, c); return nil })
	if err != nil {
		return Backup{}, err
	}
	return b, nil
}
func parse(r io.Reader, maxBytes int64, maxArchives int, archive func(Archive) error, category func(Category) error) (err error) {
	lim := &io.LimitedReader{R: r, N: maxBytes + 1}
	defer func() {
		var syntax *json.SyntaxError
		var typ *json.UnmarshalTypeError
		if errors.As(err, &syntax) || errors.As(err, &typ) || errors.Is(err, io.ErrUnexpectedEOF) || errors.Is(err, io.EOF) {
			err = fmt.Errorf("%w: %v", ErrInvalidBackup, err)
		}
		if lim.N == 0 {
			err = ErrLimit
		}
	}()
	d := json.NewDecoder(lim)
	d.UseNumber()
	expect := func(want json.Delim) error {
		t, err := d.Token()
		if err != nil {
			return err
		}
		if t != want {
			return ErrInvalidBackup
		}
		return nil
	}
	if err := expect('{'); err != nil {
		return err
	}
	seen := map[string]bool{}
	aids := map[string]bool{}
	cids := map[string]bool{}
	for d.More() {
		t, err := d.Token()
		if err != nil {
			return err
		}
		k, ok := t.(string)
		if !ok {
			return ErrInvalidBackup
		}
		if k != "archives" && k != "categories" {
			if err = skipValue(d); err != nil {
				return err
			}
			continue
		}
		if seen[k] {
			return fmt.Errorf("%w: duplicate %s", ErrInvalidBackup, k)
		}
		seen[k] = true
		if err = expect('['); err != nil {
			return err
		}
		for d.More() {
			if k == "archives" {
				if len(aids) >= maxArchives {
					return ErrLimit
				}
				var a Archive
				if err = d.Decode(&a); err != nil {
					return err
				}
				a.ArcID = strings.ToLower(a.ArcID)
				if !validID(a.ArcID) || aids[a.ArcID] {
					return fmt.Errorf("%w: invalid or duplicate archive id", ErrInvalidBackup)
				}
				aids[a.ArcID] = true
				err = archive(a)
			} else {
				var c Category
				if err = d.Decode(&c); err != nil {
					return err
				}
				if !validCategory(c) || cids[c.CatID] {
					return fmt.Errorf("%w: invalid or duplicate category", ErrInvalidBackup)
				}
				cids[c.CatID] = true
				for i, id := range c.Archives {
					if !validID(id) {
						return fmt.Errorf("%w: invalid category member", ErrInvalidBackup)
					}
					c.Archives[i] = strings.ToLower(id)
				}
				err = category(c)
			}
			if err != nil {
				return err
			}
		}
		if err = expect(']'); err != nil {
			return err
		}
	}
	if err = expect('}'); err != nil {
		return err
	}
	if !seen["categories"] && !seen["archives"] {
		return ErrInvalidBackup
	}
	if _, err = d.Token(); !errors.Is(err, io.EOF) {
		return fmt.Errorf("%w: trailing input", ErrInvalidBackup)
	}
	return nil
}
func validCategory(c Category) bool {
	return c.CatID != "" && len(c.CatID) <= 1024 && strings.TrimSpace(c.Name) != "" && utf8.RuneCountInString(c.Name) <= 300 && len(c.Search) <= 65536 && !strings.ContainsRune(c.Name+c.CatID+c.Search, '\x00')
}

// Discard unknown top-level sections without buffering whole arrays/objects.
func skipValue(d *json.Decoder) error {
	depth := 0
	for {
		t, err := d.Token()
		if err != nil {
			return err
		}
		switch t {
		case json.Delim('{'), json.Delim('['):
			depth++
		case json.Delim('}'), json.Delim(']'):
			depth--
		}
		if depth == 0 {
			return nil
		}
	}
}
