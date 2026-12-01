// Command gencatalog regenerates the project catalog in catalog/ from the
// built-in recipes plus the extra recipes already in that folder.
//
//	go run ./scripts/gencatalog [dir]
package main

import (
	"fmt"
	"os"

	"github.com/amenyxia/llbox/internal/catalog"
)

func main() {
	dir := "catalog"
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}
	if err := catalog.WriteRepo(dir); err != nil {
		fmt.Fprintln(os.Stderr, "gencatalog:", err)
		os.Exit(1)
	}
	fmt.Println("wrote", dir)
}
