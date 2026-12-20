package credstore

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"strings"

	"github.com/thedavidweng/amazon-photos/pkg/aphotos"
)

type browserCookieJSON struct {
	Name   string `json:"name"`
	Value  string `json:"value"`
	Domain string `json:"domain"`
}

func (s *FileStore) importParsedCookies(parsed map[string]string, explicitRegion string, overrides HostOverrides) (Credentials, error) {
	creds, err := ValidateAndNormalize(parsed, explicitRegion, overrides)
	if err != nil {
		return Credentials{}, err
	}
	if err := s.Save(creds); err != nil {
		return Credentials{}, err
	}
	return creds, nil
}

func ParseCookieFile(path string) (map[string]string, error) {
	cleaned := strings.TrimSpace(path)
	if cleaned == "" {
		return nil, &aphotos.ConfigError{
			Field:   "cookie_file",
			Message: "cookie file path is required",
		}
	}
	data, err := os.ReadFile(cleaned)
	if err != nil {
		return nil, &aphotos.ConfigError{
			Field:   "cookie_file",
			Message: fmt.Sprintf("read cookie file %s: %v", cleaned, err),
			Cause:   err,
		}
	}
	return ParseCookiesData(data)
}

func ParseCookiesData(data []byte) (map[string]string, error) {
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) == 0 {
		return nil, &aphotos.ConfigError{
			Field:   "cookies",
			Message: "cookie input is empty",
		}
	}

	switch trimmed[0] {
	case '[':
		var arr []browserCookieJSON
		if err := json.Unmarshal(trimmed, &arr); err != nil {
			return nil, &aphotos.ConfigError{
				Field:   "cookies",
				Message: fmt.Sprintf("invalid JSON cookie array: %s", aphotos.Redact(err.Error())),
				Cause:   err,
			}
		}
		out := make(map[string]string, len(arr))
		for _, item := range arr {
			name := aphotos.CanonicalCookieKey(item.Name)
			val := strings.TrimSpace(item.Value)
			if name == "" || val == "" {
				continue
			}
			out[name] = val
		}
		if len(out) == 0 {
			return nil, &aphotos.ConfigError{
				Field:   "cookies",
				Message: "JSON cookie array contained no valid cookies",
			}
		}
		return out, nil

	case '{':
		var m map[string]any
		if err := json.Unmarshal(trimmed, &m); err != nil {
			return nil, &aphotos.ConfigError{
				Field:   "cookies",
				Message: fmt.Sprintf("invalid JSON cookie map: %s", aphotos.Redact(err.Error())),
				Cause:   err,
			}
		}
		if rawCookies, ok := m["cookies"]; ok {
			if subMap, ok := rawCookies.(map[string]any); ok {
				m = subMap
			}
		}
		out := make(map[string]string, len(m))
		for k, v := range m {
			strVal, ok := v.(string)
			if !ok {
				continue
			}
			name := aphotos.CanonicalCookieKey(k)
			val := strings.TrimSpace(strVal)
			if name == "" || val == "" {
				continue
			}
			out[name] = val
		}
		if len(out) == 0 {
			return nil, &aphotos.ConfigError{
				Field:   "cookies",
				Message: "JSON cookie map contained no valid cookies",
			}
		}
		return out, nil
	}

	if cookies := parseNetscapeCookies(trimmed); len(cookies) > 0 {
		return cookies, nil
	}

	if cookies := parseRawCookieHeader(string(trimmed)); len(cookies) > 0 {
		return cookies, nil
	}

	return nil, &aphotos.ConfigError{
		Field:   "cookies",
		Message: "unrecognized cookie format (expected Netscape cookies.txt, JSON array/map, or Cookie header)",
	}
}

func parseNetscapeCookies(data []byte) map[string]string {
	out := make(map[string]string)
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if after, ok := strings.CutPrefix(line, "#HttpOnly_"); ok {
			line = after
		} else if strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Split(line, "\t")
		if len(fields) < 7 {
			fields = strings.Fields(line)
			if len(fields) < 7 {
				continue
			}
		}
		name := aphotos.CanonicalCookieKey(fields[5])
		val := strings.TrimSpace(fields[6])
		if name != "" && val != "" {
			out[name] = val
		}
	}
	return out
}

func parseRawCookieHeader(raw string) map[string]string {
	out := make(map[string]string)
	lines := strings.SplitSeq(raw, "\n")
	for line := range lines {
		l := strings.TrimSpace(line)
		if l == "" || strings.HasPrefix(l, "#") {
			continue
		}
		if len(l) >= 7 && strings.EqualFold(l[:7], "cookie:") {
			l = strings.TrimSpace(l[7:])
		}
		parts := strings.SplitSeq(l, ";")
		for part := range parts {
			kv := strings.TrimSpace(part)
			if kv == "" {
				continue
			}
			eqIdx := strings.IndexByte(kv, '=')
			if eqIdx <= 0 {
				continue
			}
			k := aphotos.CanonicalCookieKey(kv[:eqIdx])
			v := strings.TrimSpace(kv[eqIdx+1:])
			v = strings.Trim(v, `"`)
			if k != "" && v != "" && !strings.ContainsAny(k, " \t") {
				out[k] = v
			}
		}
	}
	return out
}
