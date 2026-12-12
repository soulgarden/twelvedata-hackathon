package controller

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
)

const maxBodyBytes = 4 << 20

func validateRequest(c *gin.Context) {
	// Match on the raw path to keep escaped slashes inside IDs. Gin's
	// automatic query unescaping would also translate a literal '+' to space.
	for i, param := range c.Params {
		value := param.Value
		if c.Request.URL.RawPath != "" {
			var err error
			value, err = url.PathUnescape(value)
			if err != nil {
				fail(c, http.StatusBadRequest, param.Key+": invalid URL encoding")
				return
			}
		}
		if !utf8.ValidString(value) || strings.ContainsRune(value, 0) {
			fail(c, http.StatusBadRequest, param.Key+": invalid path value")
			return
		}
		c.Params[i].Value = value
	}

	if c.Request.Method == http.MethodGet {
		if err := checkQuery(c.Request.URL.RawQuery); err != nil {
			fail(c, http.StatusBadRequest, err.Error())
		}
		return
	}
	if c.Request.Method != http.MethodPost || c.FullPath() == "" {
		return
	}

	media, _, err := mime.ParseMediaType(c.GetHeader("Content-Type"))
	if err != nil || media != gin.MIMEJSON || len(c.Request.Header.Values("Content-Type")) != 1 {
		fail(c, http.StatusUnsupportedMediaType, "Content-Type: expected application/json")
		return
	}
	raw, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, maxBodyBytes))
	var tooLarge *http.MaxBytesError
	if errors.As(err, &tooLarge) {
		fail(c, http.StatusRequestEntityTooLarge, "body: request exceeds 4 MiB")
		return
	}
	if err != nil || !utf8.Valid(raw) {
		fail(c, http.StatusBadRequest, "body: expected UTF-8 JSON")
		return
	}
	kind := "rule"
	if c.FullPath() == "/eval/ticks" {
		kind = "batch"
	}
	if err := checkBody(raw, kind); err != nil {
		fail(c, http.StatusBadRequest, err.Error())
		return
	}
	c.Request.Body = io.NopCloser(bytes.NewReader(raw))
}

func checkQuery(raw string) error {
	query, err := url.ParseQuery(raw)
	if err != nil {
		return errors.New("query: invalid URL encoding for since or days")
	}
	for _, key := range []string{"days", "since"} {
		values, ok := query[key]
		if !ok {
			continue
		}
		if len(values) != 1 || strings.TrimSpace(values[0]) == "" {
			return fmt.Errorf("%s: expected exactly one nonempty value", key)
		}
		if key == "days" {
			n, err := strconv.ParseUint(values[0], 10, strconv.IntSize-1)
			if err != nil || n == 0 {
				return errors.New("days: expected a positive integer")
			}
		}
	}
	return nil
}

// Validate the wire envelope before Gin can collapse duplicate keys, accept
// case aliases, or turn a missing or null value into a zero-valued Go field.
// The service validates the rule tree in the original condition JSON.
var requiredFields = map[string]map[string]string{
	"rule":  {"name": "string", "symbols": "symbols", "condition": "condition"},
	"batch": {"ticks": "ticks"},
	"tick":  {"symbol": "string", "price": "number", "timestamp": "string"},
}

var arrayElements = map[string]string{"symbols": "string", "ticks": "tick", "": ""}

func checkBody(raw []byte, kind string) error {
	d := json.NewDecoder(bytes.NewReader(raw))
	d.UseNumber()
	if err := checkValue(d, nil, kind, 0); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("body: expected a single JSON object")
	}
	return nil
}

func checkValue(d *json.Decoder, path []byte, kind string, depth int) error {
	token, err := d.Token()
	if err != nil {
		return malformed(path, d)
	}
	switch t := token.(type) {
	case json.Delim:
		// Match encoding/json's limit before descending through tokens.
		if depth >= 10000 {
			return errors.New("body: JSON nesting exceeds decoder limit")
		}
		switch t {
		case '{':
			if kind == "" || kind == "condition" || requiredFields[kind] != nil {
				return checkObject(d, path, requiredFields[kind], depth+1)
			}
		case '[':
			if child, ok := arrayElements[kind]; ok {
				return checkArray(d, path, child, depth+1)
			}
		}
	case string:
		if strings.ContainsRune(t, 0) {
			return fmt.Errorf("%s: null character in string", path)
		}
		if kind == "string" || kind == "" {
			return nil
		}
	case json.Number:
		n, err := t.Float64()
		// ParseFloat can round an underflowing nonzero number to zero.
		mantissa, _, _ := strings.Cut(strings.ToLower(t.String()), "e")
		if err != nil || (n == 0 && strings.ContainsAny(mantissa, "123456789")) {
			return fmt.Errorf("%s: number outside float64 range", path)
		}
		if kind == "number" || kind == "" {
			return nil
		}
	case bool:
		if kind == "" {
			return nil
		}
	}
	if len(path) == 0 {
		return errors.New("body: expected a JSON object")
	}
	if kind == "" {
		return fmt.Errorf("%s: null is not allowed", path)
	}
	switch kind {
	case "symbols", "ticks":
		kind = "array"
	case "condition", "tick":
		kind = "object"
	}
	return fmt.Errorf("%s: expected %s", path, kind)
}

func checkArray(d *json.Decoder, path []byte, child string, depth int) error {
	for i := 0; d.More(); i++ {
		p := strconv.AppendInt(append(path, '['), int64(i), 10)
		if err := checkValue(d, append(p, ']'), child, depth); err != nil {
			return err
		}
	}
	if _, err := d.Token(); err != nil {
		return malformed(path, d)
	}
	return nil
}

func checkObject(d *json.Decoder, path []byte, fields map[string]string, depth int) error {
	seen := make(map[string]bool)
	prefix := path
	if len(prefix) != 0 {
		prefix = append(prefix, '.')
	}
	for d.More() {
		token, err := d.Token()
		if err != nil {
			return malformed(path, d)
		}
		key, ok := token.(string)
		if !ok || strings.ContainsRune(key, 0) {
			return malformed(path, d)
		}
		p := append(prefix, key...)
		if seen[key] {
			return fmt.Errorf("%s: duplicate key", p)
		}
		seen[key] = true
		kind, ok := fields[key]
		if fields != nil && !ok {
			return fmt.Errorf("%s: unexpected field", p)
		}
		if err := checkValue(d, p, kind, depth); err != nil {
			return err
		}
	}
	if _, err := d.Token(); err != nil {
		return malformed(path, d)
	}
	for key := range fields {
		if !seen[key] {
			return fmt.Errorf("%s%s: required field", prefix, key)
		}
	}
	return nil
}

func malformed(path []byte, d *json.Decoder) error {
	if len(path) == 0 {
		path = []byte("body")
	}
	return fmt.Errorf("%s: malformed JSON at byte %d", path, d.InputOffset())
}
