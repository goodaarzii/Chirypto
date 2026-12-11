package main

import (
	"fmt"
	"os"

	"github.com/goodaarzii/Chirypto/internal/platform/buildinfo"
)

func main() {
	if len(os.Args) == 2 && (os.Args[1] == "--version" || os.Args[1] == "-version") {
		fmt.Println(buildinfo.String())
		return
	}

	fmt.Println("Chirypto Realtime Gateway scaffold: runtime behavior is not implemented yet.")
}
