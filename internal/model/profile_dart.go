package model

import (
	"fmt"
	"regexp"
	"sort"
	"strings"
)

var dartPackageName = regexp.MustCompile(`^[a-z][a-z0-9_]{0,127}$`)
var dartLanguageVersion = regexp.MustCompile(`^3\.[0-9]{1,2}$`)

type DartProfile struct {
	SchemaVersion  int64         `json:"schema_version"`
	Language       string        `json:"language"`
	SDKVersion     string        `json:"sdk_version"`
	SDKDigest      string        `json:"sdk_digest"`
	ProviderDigest string        `json:"provider_digest"`
	Packages       []DartPackage `json:"packages"`
}

type DartPackage struct {
	Name            string `json:"name"`
	LibraryRoot     string `json:"library_root"`
	LanguageVersion string `json:"language_version"`
}

func (p *DartProfile) normalizedProfile() (EffectiveProfile, error) {
	if p == nil || p.SchemaVersion != 1 || p.Language != "dart" ||
		p.SDKVersion != "3.13.2" || !lowerHex(p.SDKDigest, 64) ||
		!lowerHex(p.ProviderDigest, 64) || len(p.Packages) < 1 || len(p.Packages) > 64 {
		return nil, fmt.Errorf("invalid Dart profile")
	}
	normalized := *p
	normalized.Packages = append([]DartPackage{}, p.Packages...)
	sort.Slice(normalized.Packages, func(i, j int) bool {
		return normalized.Packages[i].Name < normalized.Packages[j].Name
	})
	roots := map[string]bool{}
	for i, pkg := range normalized.Packages {
		root := strings.ToLower(pkg.LibraryRoot)
		if !dartPackageName.MatchString(pkg.Name) || !dartLanguageVersion.MatchString(pkg.LanguageVersion) ||
			ValidateRelativePath(pkg.LibraryRoot, false) != nil || roots[root] ||
			i > 0 && normalized.Packages[i-1].Name == pkg.Name {
			return nil, fmt.Errorf("invalid Dart package")
		}
		for previous := range roots {
			if strings.HasPrefix(previous, root+"/") || strings.HasPrefix(root, previous+"/") {
				return nil, fmt.Errorf("overlapping Dart package roots")
			}
		}
		roots[root] = true
	}
	return &normalized, nil
}
