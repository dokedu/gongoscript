package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"
)

const (
	dir      = ".test262/"
	revision = "250f204f23a9249ff204be2baec29600faae7b75"
	baseline = "bf492e12017fb25621080676ddb8cd4fa60b7a9d"
	current  = "3700e7070d82b3d4db6e609486fdd5f214ba9133"
)

type pin struct {
	ref, manifestHash, skipHash, pathsHash string
	count, skipped                         int
}

var pins = []pin{
	{baseline, "4f9674b9e36655de0f012aad734742828abbfab4fcf49e2aec298d482e9d94e4", "cb02603ddddda98c3d3d197777ca6095db4c96465a802e8e06134681e7727a92", "fa693845a9ee772d93e467bf2ad4967730890a906e0b15d859ff7631ba33b625", 22469, 2667},
	{current, "b731c9985bb5cefdc618eca439688164063426f0596cd1cf83de24cfed3a56f6", "eefef970f0a473384b0fe083f934d6127e17189220a1c22b8483acfadf7e6999", "58319a238344307474009aa051896aa352b17ae73cf7248b2bfd376f4fb93a31", 23814, 3103},
}

func digest(b []byte) string { return fmt.Sprintf("%x", sha256.Sum256(b)) }

func input(name, url, hash string, sync bool) ([]byte, error) {
	path := dir + name
	b, err := os.ReadFile(path)
	if err == nil && digest(b) == hash {
		return b, nil
	}
	if !sync {
		return nil, fmt.Errorf("missing or invalid %s; run mise run test262-sync", path)
	}
	fmt.Println("fetching", url)
	client := http.Client{Timeout: 2 * time.Minute}
	resp, err := client.Get(url)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("%s: %s", url, resp.Status)
	}
	b, err = io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, err
	}
	if got := digest(b); got != hash {
		return nil, fmt.Errorf("%s: unexpected SHA-256 %s", url, got)
	}
	return b, os.WriteFile(path, b, 0644)
}

// Only the YAML forms used by the pinned frontmatter: inline and block
// sequences of identifiers, and the two indented negative fields.
type metadata struct {
	flags, features, includes []string
	phase, expected           string
}

func parse(src string) (metadata, string) {
	var m metadata
	_, tail, ok := strings.Cut(src, "/*---")
	if !ok {
		return m, src
	}
	header, code, _ := strings.Cut(tail, "---*/")
	var list *[]string
	var negative bool
	for line := range strings.SplitSeq(strings.ReplaceAll(header, "\r", "\n"), "\n") {
		key, val, _ := strings.Cut(line, ":")
		val = strings.TrimSpace(val)
		if strings.HasPrefix(line, " ") {
			if negative {
				switch strings.TrimSpace(key) {
				case "phase":
					m.phase = val
				case "type":
					m.expected = val
				}
			}
			if item, ok := strings.CutPrefix(strings.TrimSpace(line), "- "); list != nil && ok {
				*list = append(*list, item)
			}
			continue
		}
		negative = key == "negative"
		list = nil
		switch key {
		case "flags":
			list = &m.flags
		case "features":
			list = &m.features
		case "includes":
			list = &m.includes
		}
		if list != nil && val != "" {
			for item := range strings.SplitSeq(strings.Trim(val, "[]"), ",") {
				if v := strings.Trim(item, " \t'\""); v != "" {
					*list = append(*list, v)
				}
			}
		}
	}
	return m, code
}

type manifest struct {
	Revision                                       string
	Directories, Harness, Sources, Flags, Features []string
	Boundaries                                     map[string]string
	patterns                                       []*regexp.Regexp
	skipped                                        map[string]bool
}

func load(p pin, sync bool) (manifest, error) {
	var m manifest
	base := "https://raw.githubusercontent.com/anomalyco/psychoscript/" + p.ref + "/test/test262/"
	b, err := input(p.ref+".json", base+"manifest.json", p.manifestHash, sync)
	if err != nil {
		return m, err
	}
	if err = json.Unmarshal(b, &m); err != nil {
		return m, err
	}
	if m.Revision != revision {
		return m, fmt.Errorf("unexpected revision %s", m.Revision)
	}
	for name, pattern := range m.Boundaries {
		if name != "Symbol" {
			m.patterns = append(m.patterns, regexp.MustCompile(pattern))
		}
	}
	b, err = input(p.ref+".txt", base+"skipped.txt", p.skipHash, sync)
	if err != nil {
		return m, err
	}
	m.skipped = map[string]bool{}
	for line := range strings.SplitSeq(string(b), "\n") {
		if file, _, ok := strings.Cut(line, "#"); ok {
			m.skipped[strings.TrimSpace(file)] = true
		}
	}
	return m, nil
}

// RE2 has no negative lookahead. Check every Symbol token's suffix.
var symbol = regexp.MustCompile(`\bSymbol\b`)
var iterator = regexp.MustCompile(`^\.(iterator|asyncIterator)\b`)

func (m manifest) accepts(file string, meta metadata, code string) bool {
	root, _, _ := strings.Cut(file, "/")
	if !slices.Contains(m.Directories, root) {
		return false
	}
	for _, f := range meta.flags {
		if slices.Contains(m.Flags, f) {
			return false
		}
	}
	for _, f := range meta.features {
		if slices.Contains(m.Features, f) {
			return false
		}
	}
	for _, f := range meta.includes {
		if !slices.Contains(m.Harness, f) && !slices.Contains(m.Sources, f) {
			return false
		}
	}
	for _, i := range symbol.FindAllStringIndex(code, -1) {
		if !iterator.MatchString(code[i[1]:]) {
			return false
		}
	}
	for _, re := range m.patterns {
		if re.MatchString(code) {
			return false
		}
	}
	return true
}

type fixture struct {
	path, source string
	meta         metadata
	groups       map[string]string
}

func corpus(sync bool) ([]fixture, map[string]string, error) {
	if err := os.MkdirAll(dir, 0755); err != nil {
		return nil, nil, err
	}
	data, err := input("test262.tar.gz", "https://codeload.github.com/tc39/test262/tar.gz/"+revision, "91b28348e246f8e0fee9d923fc567890b9d742554892da69e0e8ba117948e425", sync)
	if err != nil {
		return nil, nil, err
	}
	manifests := map[string]manifest{}
	for _, p := range pins {
		m, err := load(p, sync)
		if err != nil {
			return nil, nil, err
		}
		manifests[p.ref] = m
	}
	gz, err := gzip.NewReader(bytes.NewReader(data))
	if err != nil {
		return nil, nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	var cases []fixture
	harness := map[string]string{}
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, nil, err
		}
		path := strings.TrimPrefix(h.Name, "test262-"+revision+"/")
		if !strings.HasSuffix(path, ".js") || strings.HasSuffix(path, "_FIXTURE.js") {
			continue
		}
		file, test := strings.CutPrefix(path, "test/")
		include := strings.TrimPrefix(path, "harness/")
		if !test && !slices.Contains(manifests[current].Sources, include) {
			continue
		}
		b, err := io.ReadAll(tr)
		if err != nil {
			return nil, nil, err
		}
		src := strings.TrimPrefix(string(b), "\uFEFF")
		if !test {
			harness[include] = src
			continue
		}
		meta, code := parse(src)
		groups := map[string]string{}
		for ref, m := range manifests {
			if m.accepts(file, meta, code) {
				groups[ref] = "passing"
				if m.skipped[file] {
					groups[ref] = "skipped"
				}
			}
		}
		if len(groups) > 0 {
			cases = append(cases, fixture{file, src, meta, groups})
		}
	}
	slices.SortFunc(cases, func(a, b fixture) int { return strings.Compare(a.path, b.path) })
	for _, p := range pins {
		m := manifests[p.ref]
		for _, name := range m.Sources {
			if harness[name] == "" {
				return nil, nil, fmt.Errorf("missing harness %s", name)
			}
		}
		var paths strings.Builder
		n, skip := 0, 0
		for _, c := range cases {
			if g := c.groups[p.ref]; g != "" {
				paths.WriteString(c.path + "\n")
				n++
				if g == "skipped" {
					skip++
				}
			}
		}
		hash := digest([]byte(paths.String()))
		if hash != p.pathsHash || n != p.count || skip != p.skipped || skip != len(m.skipped) {
			return nil, nil, fmt.Errorf("%s selection mismatch: %d files, %d skipped, SHA-256 %s", p.ref, n, skip, hash)
		}
		fmt.Printf("%s: %d passing + %d skipped = %d selected\n", p.ref[:8], n-skip, skip, n)
	}
	return cases, harness, nil
}
