// Command catalog writes the catalog.json that Silo reads to install and
// update the plugin from this repository's GitHub releases.
//
//	catalog -version 1.2.3 -repo https://github.com/owner/name dist/plugin-linux-amd64 ...
package main

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"strings"

	pluginv1 "github.com/Silo-Server/silo-plugin-sdk/pkg/pluginproto/silo/plugin/v1"
	"google.golang.org/protobuf/encoding/protojson"
)

type binary struct {
	URL      string `json:"url"`
	Checksum string `json:"checksum"`
}

type entry struct {
	// Silo decodes this with encoding/json, which wants enums as numbers, so
	// it has to be written with encoding/json too.
	Manifest *pluginv1.PluginManifest `json:"manifest"`
	RepoURL  string                   `json:"repo_url"`
	Tag      string                   `json:"tag"`
	Binaries map[string]binary        `json:"binaries"`
}

func main() {
	log.SetFlags(0)
	version := flag.String("version", "", "version being released")
	repo := flag.String("repo", "", "address of the GitHub repository")
	flag.Parse()
	if *version == "" || *repo == "" || flag.NArg() == 0 {
		log.Fatal("usage: catalog -version V -repo URL plugin-os-arch...")
	}
	source, err := os.ReadFile("manifest.json")
	if err != nil {
		log.Fatal(err)
	}
	out, err := build(source, *version, *repo, flag.Args())
	if err != nil {
		log.Fatal(err)
	}
	fmt.Println(string(out))
}

func build(source []byte, version, repo string, files []string) ([]byte, error) {
	var manifest pluginv1.PluginManifest
	if err := protojson.Unmarshal(source, &manifest); err != nil {
		return nil, fmt.Errorf("read the manifest: %w", err)
	}
	manifest.Version, manifest.Checksum = version, "" // each binary has its own
	e := entry{Manifest: &manifest, RepoURL: repo, Tag: "v" + version, Binaries: map[string]binary{}}
	for _, file := range files {
		name := filepath.Base(file)
		platform := strings.Split(strings.TrimPrefix(name, "plugin-"), "-")
		if len(platform) != 2 {
			return nil, fmt.Errorf("%s isn't named plugin-os-arch", name)
		}
		data, err := os.ReadFile(file)
		if err != nil {
			return nil, err
		}
		sum := sha256.Sum256(data)
		e.Binaries[platform[0]+"/"+platform[1]] = binary{
			URL:      repo + "/releases/download/" + e.Tag + "/" + name,
			Checksum: hex.EncodeToString(sum[:]),
		}
	}
	return json.MarshalIndent(map[string][]entry{"plugins": {e}}, "", "  ")
}
