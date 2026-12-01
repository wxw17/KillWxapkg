package compat

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"os"
	"path/filepath"
	"strings"
)

// RestoreTabIcons resolves only native tabBar entries with verifiable image data.
// Existing image paths win; custom tab/menu behavior is never synthesized.
func RestoreTabIcons(root string, tab map[string]interface{}) ([]string, error) {
	changes := []string{}
	var failures []error
	for index, value := range array(tab["list"]) {
		entry, ok := value.(map[string]interface{})
		if !ok {
			continue
		}
		if p, ok := entry["pagePath"].(string); ok && strings.HasSuffix(p, ".html") {
			entry["pagePath"] = strings.TrimSuffix(p, ".html")
			changes = append(changes, "tabBar.pagePath")
		}
		for _, pair := range [][2]string{{"iconData", "iconPath"}, {"selectedIconData", "selectedIconPath"}} {
			encoded, ok := entry[pair[0]].(string)
			if !ok || encoded == "" {
				continue
			}
			if existing, ok := entry[pair[1]].(string); ok && existing != "" {
				if p, e := localPath(root, existing); e == nil {
					if st, e := os.Stat(p); e == nil && !st.IsDir() {
						delete(entry, pair[0])
						changes = append(changes, "tabBar."+pair[0])
						continue
					}
				}
			}
			payload := encoded
			if strings.HasPrefix(payload, "data:") {
				p := strings.Index(payload, ",")
				if p < 0 || !strings.Contains(payload[:p], ";base64") {
					failures = append(failures, fmt.Errorf("tab %d invalid %s", index, pair[0]))
					continue
				}
				payload = payload[p+1:]
			}
			decoded, e := base64.StdEncoding.DecodeString(strings.Join(strings.Fields(payload), ""))
			if e != nil {
				decoded, e = base64.RawStdEncoding.DecodeString(strings.Join(strings.Fields(payload), ""))
			}
			if e != nil {
				failures = append(failures, fmt.Errorf("tab %d invalid base64 %s", index, pair[0]))
				continue
			}
			if len(decoded) > 1024*1024 {
				failures = append(failures, fmt.Errorf("tab %d icon too large", index))
				continue
			}
			cfg, format, e := image.DecodeConfig(bytes.NewReader(decoded))
			if e != nil || (format != "png" && format != "jpeg") || cfg.Width <= 0 || cfg.Height <= 0 {
				failures = append(failures, fmt.Errorf("tab %d unsupported image %s", index, pair[0]))
				continue
			}
			suffix := ".png"
			if format == "jpeg" {
				suffix = ".jpg"
			}
			filename := fmt.Sprintf("__restored_icons__/tab-%d-%s%s", index, pair[1], suffix)
			path, e := localPath(root, filename)
			if e != nil {
				return changes, e
			}
			if e = os.MkdirAll(filepath.Dir(path), 0755); e != nil {
				return changes, e
			}
			if old, e := os.ReadFile(path); e == nil && !bytes.Equal(old, decoded) {
				failures = append(failures, fmt.Errorf("tab %d target icon already exists with different bytes", index))
				continue
			}
			f, e := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0644)
			if e == nil {
				_, e = f.Write(decoded)
				closeErr := f.Close()
				if e == nil {
					e = closeErr
				}
			} else if errors.Is(e, os.ErrExist) {
				e = nil
			}
			if e != nil {
				return changes, e
			}
			entry[pair[1]] = filename
			delete(entry, pair[0])
			changes = append(changes, filename)
		}
	}
	return changes, errors.Join(failures...)
}
