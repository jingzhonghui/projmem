package main

import (
	"context"
	"fmt"
	"os"

	"projmem/internal/mcpserver"
	"projmem/internal/projmem"
)

func main() {
	if err := mcpserver.Serve(context.Background(), os.Stdin, os.Stdout, projmem.Home()); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
