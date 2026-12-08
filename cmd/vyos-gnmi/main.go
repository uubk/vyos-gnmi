package main

import (
	"fmt"
	"os"

	"github.com/uubk/vyos-gnmi/internal/gateway"
)

func main() {
	if err := gateway.Main(os.Args[1:], os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
