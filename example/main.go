// Package main is the example application's entry point: `go run .
// serve`, `go run . migrate`, and the rest of the CLI.
package main

import (
	"github.com/genesysflow/go-genesys"
	"github.com/genesysflow/go-genesys/example/bootstrap"
)

func main() {
	genesys.Run(bootstrap.App())
}
