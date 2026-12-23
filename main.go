// Command entraws signs in to AWS through Microsoft Entra ID in the user's own browser.
package main

import (
	"os"

	"github.com/itsthangtran/entraws/internal/cli"
)

func main() {
	os.Exit(cli.Run(os.Args[1:], os.Stdout, os.Stderr))
}
