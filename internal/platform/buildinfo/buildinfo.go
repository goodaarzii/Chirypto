package buildinfo

import (
	"fmt"
	"runtime"
)

var Version = "dev"
var Commit = "unknown"

func String() string {
	return fmt.Sprintf("Chirypto version %s, commit %s, %s", Version, Commit, runtime.Version())
}
