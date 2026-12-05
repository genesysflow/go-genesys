package commands

import (
	"fmt"
	"sort"

	"github.com/genesysflow/go-genesys/contracts"
	"github.com/genesysflow/go-genesys/providers"
	"github.com/spf13/cobra"
)

// RouteListCommand creates the route:list command.
func RouteListCommand(app contracts.Application) *cobra.Command {
	return &cobra.Command{
		Use:   "route:list",
		Short: "List all registered routes",
		RunE: func(cmd *cobra.Command, args []string) error {
			// Built exactly as `serve` builds it, so what is listed is
			// what is served, and a route file that fails here fails there.
			kernel, err := providers.HTTPKernel(app)
			if err != nil {
				return err
			}
			routes := kernel.Router().Routes()
			if len(routes) == 0 {
				fmt.Println("No routes registered.")
				return nil
			}

			sort.Slice(routes, func(i, j int) bool {
				if routes[i].GetPath() == routes[j].GetPath() {
					return routes[i].GetMethod() < routes[j].GetMethod()
				}
				return routes[i].GetPath() < routes[j].GetPath()
			})

			fmt.Printf("%-8s %-40s %s\n", "METHOD", "PATH", "NAME")
			for _, route := range routes {
				fmt.Printf("%-8s %-40s %s\n", route.GetMethod(), route.GetPath(), route.GetName())
			}
			fmt.Printf("\n%d route(s)\n", len(routes))
			return nil
		},
	}
}
