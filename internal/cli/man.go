package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"
	"github.com/spf13/cobra/doc"
)

func newManCommand() *cobra.Command {
	var dir string
	cmd := &cobra.Command{
		Use:   "man",
		Short: "Generate man pages for dbtote and its subcommands",
		RunE: func(cmd *cobra.Command, args []string) error {
			if err := os.MkdirAll(dir, 0o755); err != nil {
				return exitError{code: 1, err: err}
			}
			header := &doc.GenManHeader{Title: "DBTOTE", Section: "1"}
			if err := doc.GenManTree(cmd.Root(), header, dir); err != nil {
				return exitError{code: 1, err: fmt.Errorf("cli: generate man pages: %w", err)}
			}
			fmt.Fprintln(cmd.OutOrStdout(), "wrote man pages to", dir)
			return nil
		},
	}
	cmd.Flags().StringVar(&dir, "dir", ".", "Directory to write the man pages into")
	return cmd
}
