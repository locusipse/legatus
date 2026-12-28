package config

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

// testdata/contract holds one listing of each tool, as the tool's own tests
// keep it: lgs reads every member of it.
func TestTheContractWithTheTools(t *testing.T) {
	for file, first := range map[string]string{"forma-config.json": "centurion", "planar-config.json": "explorer"} {
		data, err := os.ReadFile(filepath.Join("..", "..", "testdata", "contract", file))
		if err != nil {
			t.Fatal(err)
		}
		var listing Listing
		dec := json.NewDecoder(bytes.NewReader(data))
		dec.DisallowUnknownFields()
		if err := dec.Decode(&listing); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
		if listing.Format != Format || listing.File == "" || len(listing.Settings) == 0 ||
			listing.Settings[0].Name != first || !listing.Settings[0].Widens || listing.Settings[0].Env == "" {
			t.Errorf("%s: %+v", file, listing)
		}
	}
}
