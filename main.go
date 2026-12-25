package main

// Portions ported from https://github.com/arkenoi/timeline-export (MIT; see LICENSE.timeline-export).

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"strings"
)

const usageText = `usage: gmaps-timeline-sync COMMAND [options]

commands:
  sync    download, archive, and write the new data
  status  show each device in the archive
  export  make a full file from the archive
  places  find names of new places
  report  show the travel modes

"gmaps-timeline-sync COMMAND -h" shows the options of a command.
`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// run returns the exit status: 0 good, 1 error, 3 backup too old.
func run(args []string, stdout, stderr io.Writer) int {
	commands := map[string]func([]string, io.Writer, io.Writer) int{
		"sync":   runSync,
		"status": runStatus,
		"export": runExport,
		"places": runPlaces,
		"report": runReport,
	}
	if len(args) > 0 {
		if command, ok := commands[args[0]]; ok {
			return command(args[1:], stdout, stderr)
		}
		if args[0] == "help" || args[0] == "-h" || args[0] == "--help" {
			fmt.Fprint(stdout, usageText)
			return 0
		}
	}
	fmt.Fprint(stderr, usageText)
	return 1
}

func newFlags(name string, stderr io.Writer) *flag.FlagSet {
	flags := flag.NewFlagSet(name, flag.ContinueOnError)
	flags.SetOutput(stderr)
	return flags
}

// parseFlags parses a command line without positional arguments and with a
// state directory. When ok is false, the command ends with the given status.
func parseFlags(flags *flag.FlagSet, args []string, stateDir *string) (status int, ok bool) {
	err := flags.Parse(args)
	if errors.Is(err, flag.ErrHelp) {
		return 0, false
	}
	if err != nil {
		return 1, false
	}
	if flags.NArg() != 0 || *stateDir == "" {
		fmt.Fprintf(flags.Output(), "%s needs -state-dir DIR and takes no other arguments\n", flags.Name())
		flags.Usage()
		return 1, false
	}
	return 0, true
}

// fail prints an error and returns exit status 1.
func fail(stderr io.Writer, message any) int {
	fmt.Fprintln(stderr, message)
	return 1
}

// testEndpoint replaces a Google address in tests. Only a loopback address is
// accepted, so the environment cannot send a secret to another machine.
func testEndpoint(variable, address string) string {
	if value := os.Getenv(variable); strings.HasPrefix(value, "http://127.0.0.1:") {
		return value
	}
	return address
}
