package statefile_test

import (
	"fmt"
	"log"
	"os"

	"github.com/djylb/cfgfile/statefile"
)

// Write a checkpoint and read it back, as after a restart.
func ExampleDir_PutSync() {
	root, err := os.MkdirTemp("", "example")
	if err != nil {
		log.Fatal(err)
	}
	type checkpoint struct {
		Version int `json:"version"`
		Offset  int `json:"offset"`
	}
	dir := statefile.Open(statefile.OSFS{Root: root}, statefile.Options{})
	if err := dir.PutSync("checkpoint.json", checkpoint{Version: 1, Offset: 4096}, 0o600); err != nil {
		log.Fatal(err)
	}
	var c checkpoint
	if err := dir.Load("checkpoint.json", 1, &c); err != nil {
		log.Fatal(err)
	}
	fmt.Println(c.Offset)
	if err := os.RemoveAll(root); err != nil {
		log.Fatal(err)
	}
	// Output: 4096
}
