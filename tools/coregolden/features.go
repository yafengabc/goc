package main

import (
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
)

type featureManifest struct {
	Cases map[string][]string `json:"cases"`
}

func loadFeatureManifest(path string) (map[string][]string, error) {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var m featureManifest
	if err := json.Unmarshal(data, &m); err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	if m.Cases == nil {
		return nil, fmt.Errorf("%s: missing cases object", path)
	}
	for name, tags := range m.Cases {
		seen := map[string]bool{}
		for _, tag := range tags {
			if strings.TrimSpace(tag) == "" || strings.Contains(tag, ",") {
				return nil, fmt.Errorf("%s: case %q has invalid feature tag %q", path, name, tag)
			}
			if seen[tag] {
				return nil, fmt.Errorf("%s: case %q repeats feature tag %q", path, name, tag)
			}
			seen[tag] = true
		}
		if len(tags) == 0 {
			return nil, fmt.Errorf("%s: case %q has no feature tags", path, name)
		}
		sort.Strings(tags)
		m.Cases[name] = tags
	}
	return m.Cases, nil
}

func validateFeatureManifest(features map[string][]string, names []string) error {
	known := make(map[string]bool, len(names))
	for _, name := range names {
		known[name] = true
		if _, ok := features[name]; !ok {
			return fmt.Errorf("features.json: missing annotation for golden case %q", name)
		}
	}
	for name := range features {
		if !known[name] {
			return fmt.Errorf("features.json: annotation for unknown golden case %q", name)
		}
	}
	return nil
}

func hasFeature(tags []string, want string) bool {
	for _, tag := range tags {
		if tag == want {
			return true
		}
	}
	return false
}

func printFeatureMatrix(names []string, features map[string][]string) {
	counts := map[string]int{}
	for _, name := range names {
		tags := features[name]
		for _, tag := range tags {
			counts[tag]++
		}
		fmt.Printf("%-22s %s\n", name, strings.Join(tags, ","))
	}
	var tags []string
	for tag := range counts {
		tags = append(tags, tag)
	}
	sort.Strings(tags)
	fmt.Printf("\ncases=%d features=%d\n", len(names), len(tags))
	for _, tag := range tags {
		fmt.Printf("  %-18s %d\n", tag, counts[tag])
	}
}

func printFeatureTags(features map[string][]string) {
	seen := map[string]bool{}
	for _, tags := range features {
		for _, tag := range tags {
			seen[tag] = true
		}
	}
	var all []string
	for tag := range seen {
		all = append(all, tag)
	}
	sort.Strings(all)
	for _, tag := range all {
		fmt.Println(tag)
	}
}
