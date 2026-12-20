package internal

import (
	"bytes"
	"encoding/json"
	"io"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

const modulePath = "github.com/TheSlopMachine/yt-dlu"

type listedPackage struct {
	ImportPath string   `json:"ImportPath"`
	Imports    []string `json:"Imports"`
	Standard   bool     `json:"Standard"`
}

func TestArchitectureBoundaries(t *testing.T) {
	packages := loadModulePackages(t)

	for _, current := range packages {
		relativePackage := relativeImportPath(current.ImportPath)

		for _, imported := range current.Imports {
			switch relativePackage {
			case "media", "cache", "template":
				if isExternalOrModuleImport(imported) {
					t.Errorf("layer 0 package %s must use stdlib only, imports %s", relativePackage, imported)
				}
			}

			if isPackageOrChild(relativePackage, "extract") && isModulePackageOrChild(imported, "transport") {
				t.Errorf("package %s must not import transport (%s)", relativePackage, imported)
			}

			if isPackageOrChild(relativePackage, "downloader") && isModulePackageOrChild(imported, "extractor") {
				t.Errorf("package %s must not import extractor (%s)", relativePackage, imported)
			}

			if isPackageOrChild(relativePackage, "pipeline") &&
				(isModulePackageOrChild(imported, "downloader") || isModulePackageOrChild(imported, "extractor")) {
				t.Errorf("package %s must not import downloader or extractor (%s)", relativePackage, imported)
			}

			if relativePackage == "." &&
				(isExternalPrefix(imported, "github.com/spf13/cobra") || isExternalPrefix(imported, "github.com/TheSlopMachine/lifecycle")) {
				t.Errorf("root package ytdlu must not import %s", imported)
			}

			if isExternalPrefix(imported, "github.com/TheSlopMachine/gopher-lua") && relativePackage != "extractor/lua" {
				t.Errorf("gopher-lua is restricted to extractor/lua, imported by %s (%s)", relativePackage, imported)
			}

			if isExternalPrefix(imported, "github.com/TheSlopMachine/proxypool/v2") &&
				!slices.Contains([]string{"transport/proxypool", "internal/cli"}, relativePackage) {
				t.Errorf("proxypool/v2 is restricted to transport/proxypool and internal/cli, imported by %s (%s)", relativePackage, imported)
			}

			if (isExternalPrefix(imported, "github.com/spf13/cobra") || isExternalPrefix(imported, "github.com/TheSlopMachine/lifecycle")) &&
				relativePackage != "internal/cli" {
				t.Errorf("cobra and lifecycle are restricted to internal/cli, imported by %s (%s)", relativePackage, imported)
			}
		}
	}
}

func loadModulePackages(t *testing.T) []listedPackage {
	t.Helper()
	command := exec.Command("go", "list", "-json", "./...")
	command.Dir = filepath.Clean("..")
	output, err := command.Output()
	if err != nil {
		t.Fatalf("go list -json ./...: %v", err)
	}

	decoder := json.NewDecoder(bytes.NewReader(output))
	var packages []listedPackage
	for {
		var item listedPackage
		err := decoder.Decode(&item)
		if err == io.EOF {
			break
		}
		if err != nil {
			t.Fatalf("decode go list output: %v", err)
		}
		packages = append(packages, item)
	}
	if len(packages) == 0 {
		t.Fatal("go list returned zero packages")
	}
	return packages
}

func relativeImportPath(importPath string) string {
	if importPath == modulePath {
		return "."
	}
	return strings.TrimPrefix(importPath, modulePath+"/")
}

func isPackageOrChild(relativePath, target string) bool {
	return relativePath == target || strings.HasPrefix(relativePath, target+"/")
}

func isModulePackageOrChild(importPath, target string) bool {
	fullTarget := modulePath + "/" + target
	return importPath == fullTarget || strings.HasPrefix(importPath, fullTarget+"/")
}

func isExternalPrefix(importPath, prefix string) bool {
	return importPath == prefix || strings.HasPrefix(importPath, prefix+"/")
}

func isExternalOrModuleImport(importPath string) bool {
	if strings.HasPrefix(importPath, modulePath) {
		return true
	}
	firstSegment, _, _ := strings.Cut(importPath, "/")
	return strings.Contains(firstSegment, ".")
}
