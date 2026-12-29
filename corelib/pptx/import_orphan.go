package pptx

import (
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// relsSourceDir returns the package directory whose parts a .rels file
// describes. The package root relationship file has an empty directory.
func relsSourceDir(relsName string) (string, bool) {
	relsName = strings.TrimPrefix(filepath.ToSlash(relsName), "/")
	if !strings.HasSuffix(relsName, ".rels") {
		return "", false
	}
	if relsName == "_rels/.rels" {
		return "", true
	}
	if idx := strings.LastIndex(relsName, "/_rels/"); idx >= 0 {
		return relsName[:idx], true
	}
	if strings.HasPrefix(relsName, "_rels/") {
		return "", true
	}
	return "", false
}

// resolveRelsTarget resolves a relationship Target against the directory of
// its source part. Unlike resolvePart it accepts an empty root directory
// without inventing a leading slash.
func resolveRelsTarget(dir, target string) string {
	target = strings.TrimSpace(filepath.ToSlash(target))
	if target == "" {
		return ""
	}
	if strings.HasPrefix(target, "/") {
		clean := path.Clean(strings.TrimPrefix(target, "/"))
		if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
			return ""
		}
		return clean
	}
	if dir == "" {
		clean := path.Clean(target)
		if clean == "." || clean == ".." || strings.HasPrefix(clean, "../") {
			return ""
		}
		return clean
	}
	return resolvePart(dir, target)
}

// partRelsName returns the .rels companion that belongs to a package part.
func partRelsName(part string) string {
	part = strings.TrimPrefix(filepath.ToSlash(part), "/")
	dir := path.Dir(part)
	base := path.Base(part)
	if dir == "." || dir == "/" {
		dir = ""
	}
	if dir == "" {
		return "_rels/" + base + ".rels"
	}
	return dir + "/_rels/" + base + ".rels"
}

// isPrunableAssetPart reports package asset parts that are only reached
// through relationships: media files, chart parts (including chart styles and
// color schemes), and embedded workbooks/data. A template page that is not in
// the output deck contributes no relationships to those parts, so an
// unreferenced asset cannot belong to the filled deck. Layout, master, theme,
// and slide parts are deliberately left alone.
func isPrunableAssetPart(name string) bool {
	name = strings.TrimPrefix(filepath.ToSlash(name), "/")
	if name == "" || strings.HasPrefix(name, "_rels/") || strings.Contains(name, "/_rels/") {
		return false
	}
	switch {
	case strings.HasPrefix(name, "ppt/media/"):
		return true
	case strings.HasPrefix(name, "ppt/charts/"):
		return true
	case strings.HasPrefix(name, "ppt/embeddings/"):
		return true
	case strings.HasPrefix(name, "ppt/tags/"):
		return true
	case strings.HasPrefix(name, "ppt/notesSlides/"):
		return true
	case strings.HasPrefix(name, "ppt/comments/"):
		return true
	default:
		return false
	}
}

// pruneOrphanParts removes candidate parts and any unreferenced asset parts
// that no remaining relationship in files references. Removing a part also
// deletes its own .rels companion and releases the targets that companion
// held, so a dropped chart takes its private workbook/style/colors with it
// while media shared with a layout or another page stays. The sorted list of
// removed part names is returned; .rels companions are not included.
func pruneOrphanParts(files map[string][]byte, candidates []string) []string {
	if len(files) == 0 {
		return nil
	}
	refs := map[string]int{}
	relTargets := map[string][]string{}
	for name, body := range files {
		dir, ok := relsSourceDir(name)
		if !ok {
			continue
		}
		root, err := parseXMLTree(body)
		if err != nil {
			continue
		}
		var targets []string
		for _, rel := range root.findAll("Relationship") {
			if strings.EqualFold(strings.TrimSpace(rel.attr("TargetMode")), "External") {
				continue
			}
			target := resolveRelsTarget(dir, rel.attr("Target"))
			if target == "" {
				continue
			}
			refs[target]++
			targets = append(targets, target)
		}
		if len(targets) > 0 {
			relTargets[name] = targets
		}
	}
	queued := map[string]bool{}
	var queue []string
	add := func(part string) {
		part = strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(part)), "/")
		if part == "" || queued[part] || refs[part] > 0 {
			return
		}
		if _, exists := files[part]; !exists {
			return
		}
		queued[part] = true
		queue = append(queue, part)
	}
	var assets []string
	for name := range files {
		if refs[name] == 0 && isPrunableAssetPart(name) {
			assets = append(assets, name)
		}
	}
	sort.Strings(assets)
	for _, part := range assets {
		add(part)
	}
	for _, candidate := range candidates {
		add(candidate)
	}
	var removed []string
	for len(queue) > 0 {
		part := queue[0]
		queue = queue[1:]
		if _, exists := files[part]; !exists {
			continue
		}
		delete(files, part)
		removed = append(removed, part)
		relName := partRelsName(part)
		if _, exists := files[relName]; !exists {
			continue
		}
		delete(files, relName)
		for _, target := range relTargets[relName] {
			if refs[target] > 0 {
				refs[target]--
			}
			if refs[target] == 0 {
				add(target)
			}
		}
	}
	sort.Strings(removed)
	return removed
}

// pruneContentTypeOverrides drops Override entries that point at parts removed
// from the package. The original slice is returned unchanged when no entry
// matches, so a package without affected overrides keeps its exact bytes.
func pruneContentTypeOverrides(original []byte, removed []string) []byte {
	if len(original) == 0 || len(removed) == 0 {
		return original
	}
	gone := map[string]bool{}
	for _, part := range removed {
		part = strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(part)), "/")
		if part != "" {
			gone[strings.ToLower(part)] = true
		}
	}
	if len(gone) == 0 {
		return original
	}
	root, err := documentElement(original)
	if err != nil {
		return original
	}
	matched := false
	for _, child := range root.children {
		if child.local != "Override" {
			continue
		}
		part := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(child.attr("PartName"))), "/")
		if gone[strings.ToLower(part)] {
			matched = true
			break
		}
	}
	if !matched {
		return original
	}
	return rewriteElementInner(original, root, func(child *xElem) bool {
		if child.local != "Override" {
			return true
		}
		part := strings.TrimPrefix(filepath.ToSlash(strings.TrimSpace(child.attr("PartName"))), "/")
		return !gone[strings.ToLower(part)]
	}, "")
}
