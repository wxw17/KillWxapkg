// Package compat prepares conservative, repeatable developer-tool scaffolding.
// It never invents business data, remote tabs, plugin privileges or identities.
package compat

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type Result struct {
	Changes  []string
	Warnings []string
}

func readObject(path string) (map[string]interface{}, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var obj map[string]interface{}
	if err = json.Unmarshal(b, &obj); err != nil {
		return nil, err
	}
	if obj == nil {
		return nil, fmt.Errorf("%s must be a JSON object", filepath.Base(path))
	}
	return obj, nil
}
func writeObject(path string, obj interface{}, exclusive bool) (bool, error) {
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&os.ModeSymlink != 0 {
		return false, fmt.Errorf("refusing symlink: %s", path)
	}
	data, err := json.MarshalIndent(obj, "", "  ")
	if err != nil {
		return false, err
	}
	data = append(data, '\n')
	if old, err := os.ReadFile(path); err == nil && bytes.Equal(old, data) {
		return false, nil
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if exclusive {
		flags = os.O_WRONLY | os.O_CREATE | os.O_EXCL
	}
	f, err := os.OpenFile(path, flags, 0644)
	if exclusive && errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	defer f.Close()
	_, err = f.Write(data)
	return err == nil, err
}
func rootDir(root string) (string, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return "", err
	}
	fi, err := os.Lstat(abs)
	if err != nil {
		return "", err
	}
	if !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
		return "", fmt.Errorf("expected a real project directory: %s", abs)
	}
	return abs, nil
}

// localPath does not follow a symlink or a path outside the restored output tree.
func localPath(root, name string) (string, error) {
	if strings.Contains(name, ":") || strings.Contains(name, "\\") {
		return "", fmt.Errorf("unsupported local path")
	}
	name = strings.TrimPrefix(name, "/")
	rel := filepath.Clean(filepath.FromSlash(name))
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) || filepath.IsAbs(rel) {
		return "", fmt.Errorf("path escapes project")
	}
	part := root
	for _, chunk := range strings.Split(rel, string(filepath.Separator)) {
		part = filepath.Join(part, chunk)
		fi, err := os.Lstat(part)
		if err == nil && fi.Mode()&os.ModeSymlink != 0 {
			return "", fmt.Errorf("symlink path")
		}
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	return filepath.Join(root, rel), nil
}
func pages(app map[string]interface{}) []string {
	result := []string{}
	for _, value := range array(app["pages"]) {
		if s, ok := value.(string); ok {
			result = append(result, s)
		}
	}
	subs := app["subPackages"]
	if subs == nil {
		subs = app["subpackages"]
	}
	for _, value := range array(subs) {
		sub, _ := value.(map[string]interface{})
		prefix, _ := sub["root"].(string)
		for _, page := range array(sub["pages"]) {
			if s, ok := page.(string); ok {
				result = append(result, strings.TrimSuffix(prefix, "/")+"/"+s)
			}
		}
	}
	return result
}
func array(value interface{}) []interface{} { a, _ := value.([]interface{}); return a }
func exclusions() []interface{} {
	result := []interface{}{}
	for _, name := range []string{"app-service.js", "appservice.app.js", "common.app.js", "webview.app.js", "app-config.json"} {
		result = append(result, map[string]interface{}{"type": "file", "value": name})
	}
	for _, suffix := range []string{".appservice.js", ".webview.js", ".wxapkg", ".html", ".map"} {
		result = append(result, map[string]interface{}{"type": "suffix", "value": suffix})
	}
	return result
}

// Prepare only creates missing project configs and recovers verifiable native
// tab icons. Existing project/private configs are byte-preserved. Results remain
// in memory for the caller's console output; no report file is generated.
func Prepare(root, appID string) (*Result, error) {
	root, err := rootDir(root)
	if err != nil {
		return nil, err
	}
	appPath, pathErr := localPath(root, "app.json")
	if pathErr != nil {
		return nil, pathErr
	}
	app, err := readObject(appPath)
	if err != nil {
		return nil, fmt.Errorf("app.json: %w", err)
	}
	result := &Result{Changes: []string{}, Warnings: []string{}}
	changes := []string{}
	tab, _ := app["tabBar"].(map[string]interface{})
	if tab != nil {
		iconChanges, iconErr := RestoreTabIcons(root, tab)
		changes = append(changes, iconChanges...)
		// Preserve invalid image data and return the recovery warning.
		if iconErr != nil {
			result.Warnings = append(result.Warnings, iconErr.Error())
		}
		if len(iconChanges) > 0 {
			if _, err = writeObject(filepath.Join(root, "app.json"), app, false); err != nil {
				return nil, err
			}
		}
	}
	projectPath := filepath.Join(root, "project.config.json")
	if _, statErr := os.Lstat(projectPath); errors.Is(statErr, os.ErrNotExist) {
		if appID == "" {
			return nil, fmt.Errorf("project.config.json missing; supply -id with the authorized AppID (not inferred from business package strings)")
		}
		if !regexp.MustCompile(`^wx[0-9a-fA-F]{16}$`).MatchString(appID) {
			return nil, fmt.Errorf("invalid AppID format")
		}
		cfg := map[string]interface{}{
			"appid": appID, "projectname": "restored-" + appID, "compileType": "miniprogram", "miniprogramRoot": "./",
			"setting":     map[string]interface{}{"urlCheck": true, "es6": true, "minified": true, "postcss": false, "localPlugins": false},
			"packOptions": map[string]interface{}{"ignore": exclusions()},
		}
		if created, err := writeObject(projectPath, cfg, true); err != nil {
			return nil, err
		} else if created {
			changes = append(changes, "project.config.json")
		}
	} else if statErr != nil {
		return nil, statErr
	}
	privatePath := filepath.Join(root, "project.private.config.json")
	if _, statErr := os.Lstat(privatePath); errors.Is(statErr, os.ErrNotExist) {
		sourcePath, pathErr := localPath(root, "project.config.json")
		if pathErr != nil {
			return nil, pathErr
		}
		source, err := os.ReadFile(sourcePath)
		if err != nil {
			return nil, fmt.Errorf("project.config.json: %w", err)
		}
		var project map[string]json.RawMessage
		if err = json.Unmarshal(source, &project); err != nil {
			return nil, fmt.Errorf("project.config.json: %w", err)
		}
		if project == nil {
			return nil, fmt.Errorf("project.config.json must be a JSON object")
		}
		cfg := map[string]interface{}{"setting": map[string]interface{}{"urlCheck": true}}
		if condition, exists := project["condition"]; exists {
			// Preserve the complete source condition, including query strings and
			// entry order. Do not replace it with synthesized page-only modes.
			cfg["condition"] = condition
			cfg["description"] = "Generated local settings; original compile conditions copied from project.config.json without changing entry parameters."
		} else {
			modes := []interface{}{}
			seen := map[string]bool{}
			for _, page := range pages(app) {
				if seen[page] || strings.HasPrefix(page, "__plugin__/") || strings.Contains(page, "://") {
					continue
				}
				js, e1 := localPath(root, page+".js")
				wxml, e2 := localPath(root, page+".wxml")
				if e1 != nil || e2 != nil {
					continue
				}
				if _, e := os.Stat(js); e != nil {
					continue
				}
				if _, e := os.Stat(wxml); e != nil {
					continue
				}
				seen[page] = true
				modes = append(modes, map[string]interface{}{"name": page, "pathName": page, "query": "", "launchMode": "default", "scene": nil})
			}
			cfg["condition"] = map[string]interface{}{"miniprogram": map[string]interface{}{"list": modes}}
			cfg["description"] = "Generated page-only compile modes because no original conditions were available; query values are empty, not recovered."
		}
		if created, err := writeObject(privatePath, cfg, true); err != nil {
			return nil, err
		} else if created {
			changes = append(changes, "project.private.config.json")
		}
	} else if statErr != nil {
		return nil, statErr
	}
	sort.Strings(changes)
	result.Changes = changes
	return result, nil
}
