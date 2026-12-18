package main

import (
	"fmt"
	"os"

	"github.com/uubk/vyos-gnmi/v2/internal/vyosconf"
)

func main() {
	if err := vyosconf.Main(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
