// Package envkv parses the KEY=VALUE environment entries shared by the shell
// and the gateway: the -e flag, the [env] table of the shell config, and the
// env list of [engine] in the gateway config.
//
// Two spellings are accepted. A bare value without '=' takes the name from the
// parent environment (e="HTTP_PROXY" copies $HTTP_PROXY); an explicit KEY=VALUE
// passes that value literally, including an empty one. On KEY=VALUE the first
// '=' separates the name from the value, so http_proxy=http://h:1080 works
// without quoting.
package envkv

import (
	"fmt"
	"os"
	"sort"
	"strings"
)

// Parse turns raw entries into a KEY=VALUE list. Names already present in
// entries are replaced in place so a later -e can override an earlier one or a
// value from the config file. An empty raw list returns nil.
func Parse(entries []string) ([]string, error) {
	if len(entries) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(entries))
	index := map[string]int{}
	for _, raw := range entries {
		key, val := split(raw)
		if key == "" {
			return nil, fmt.Errorf("env: %q is not KEY=VALUE or VAR", raw)
		}
		if i, ok := index[key]; ok {
			out[i] = key + "=" + val
			continue
		}
		index[key] = len(out)
		out = append(out, key+"="+val)
	}
	return out, nil
}

// split resolves one raw entry into its key and value.
func split(raw string) (string, string) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", ""
	}
	if i := strings.IndexByte(raw, '='); i >= 0 {
		key := strings.TrimSpace(raw[:i])
		if key == "" {
			return "", ""
		}
		return key, raw[i+1:]
	}
	return raw, os.Getenv(raw)
}

// Merge layers entries over base: names in entries replace the same names in
// base, new names are appended. Order stays stable so the written config is
// diff-friendly.
func Merge(base, entries []string) ([]string, error) {
	if len(entries) == 0 {
		return base, nil
	}
	parsed, err := Parse(entries)
	if err != nil {
		return nil, err
	}
	out := append([]string(nil), base...)
	index := map[string]int{}
	for i, kv := range out {
		if k, _, _ := strings.Cut(kv, "="); k != "" {
			index[k] = i
		}
	}
	for _, kv := range parsed {
		key, _, _ := strings.Cut(kv, "=")
		if i, ok := index[key]; ok {
			out[i] = kv
			continue
		}
		index[key] = len(out)
		out = append(out, kv)
	}
	return out, nil
}

// Sorted returns entries ordered by name for display.
func Sorted(entries []string) []string {
	out := append([]string(nil), entries...)
	sort.SliceStable(out, func(i, j int) bool {
		ki, _, _ := strings.Cut(out[i], "=")
		kj, _, _ := strings.Cut(out[j], "=")
		return ki < kj
	})
	return out
}

// Apply sets entries in this process's environment. Entries are expected to
// come from Parse. Note that Go's net/http reads only the lower-case
// http_proxy/https_proxy/no_proxy names (the upper-case forms are ignored), so
// the value that matters for proxy routing is the lower-case one.
func Apply(entries []string) error {
	for _, kv := range entries {
		key, val, ok := strings.Cut(kv, "=")
		if !ok || key == "" {
			return fmt.Errorf("env: %q is not KEY=VALUE", kv)
		}
		if err := os.Setenv(key, val); err != nil {
			return fmt.Errorf("env: set %s: %w", key, err)
		}
	}
	return nil
}

// Names returns the variable names of entries in order.
func Names(entries []string) []string {
	out := make([]string, 0, len(entries))
	for _, kv := range entries {
		k, _, _ := strings.Cut(kv, "=")
		out = append(out, k)
	}
	return out
}
