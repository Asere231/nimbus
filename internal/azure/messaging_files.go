package azure

import (
	"crypto/sha256"
	"encoding/hex"
	"log"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/Asere231/nimbus/internal/azure/servicebus"
	"github.com/Asere231/nimbus/internal/core"
)

// What a queue, a hub, an event subscription and an MQTT broker hold is one
// file each, beside the store and not in it, named by a digest of the
// resource's id because an id is longer than a file name may be.

var digestFile = regexp.MustCompile(`^([0-9a-f]{32})\.(log|json)(\.tmp)?$`)

func digestOf(id string) string {
	sum := sha256.Sum256([]byte(strings.ToLower(id)))
	return hex.EncodeToString(sum[:16])
}

// dropOrphans removes the files of entities that are gone, before anything
// reads them. A deleted entity leaves the store first and its messages after,
// so a Nimbus that stops in between leaves a file, and the next entity of the
// name would have opened with the old one's messages in it.
func (s *Server) dropOrphans(dirs ...string) {
	if s.cfg.DataDir == "" {
		return
	}
	known := map[string]bool{}
	for _, r := range s.store.List(func(r *core.Resource) bool { return r.Cloud == "azure" }) {
		known[digestOf(r.ID)] = true
		known[digestOf(r.ID+servicebus.DeadLetter)] = true
	}
	for _, dir := range dirs {
		dir = filepath.Join(s.cfg.DataDir, dir)
		files, _ := os.ReadDir(dir)
		n := 0
		for _, f := range files {
			if m := digestFile.FindStringSubmatch(f.Name()); m != nil && !known[m[1]] && os.Remove(filepath.Join(dir, f.Name())) == nil {
				n++
			}
		}
		if n > 0 {
			log.Printf("nimbus: %s: removed %d file(s) of entities that were deleted as Nimbus stopped", dir, n)
		}
	}
}
