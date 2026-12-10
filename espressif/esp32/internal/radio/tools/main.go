package main

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
)

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("normalize-xtensa", flag.ContinueOnError)
	flags.SetOutput(stderr)
	abs32 := flags.Bool("abs32", false, "emit R_XTENSA_32_ABS (64) instead of type 1 (requires a newer linker)")
	flags.Usage = func() {
		fmt.Fprintln(stderr, "Usage: normalize-xtensa [--abs32] input output")
		fmt.Fprintln(stderr, "Normalize legacy GNU Xtensa RELA objects/archives for static linking without relaxation.")
		flags.PrintDefaults()
	}
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 2 {
		flags.Usage()
		return fmt.Errorf("expected input and output paths")
	}
	input, output := flags.Arg(0), flags.Arg(1)
	data, err := os.ReadFile(input)
	if err != nil {
		return err
	}
	result, stats, err := normalize(data, *abs32)
	if err != nil {
		return fmt.Errorf("%s: %w", input, err)
	}
	if err := writeOutput(input, output, result); err != nil {
		return err
	}
	_, err = fmt.Fprintf(stdout, "%s: %d objects, %d absolute relocations, %d in-place addends folded, %d markers removed\n",
		output, stats.Objects, stats.Absolute, stats.Folded, stats.Markers)
	return err
}

// Conversion and validation finish before touching the destination. Write to a
// sibling temporary file and rename it, including when input and output coincide.
func writeOutput(input, output string, data []byte) error {
	info, err := os.Stat(output)
	if errors.Is(err, os.ErrNotExist) {
		info, err = os.Stat(input)
	}
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(filepath.Dir(output), ".normalize-xtensa-*")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if err := temp.Chmod(info.Mode().Perm()); err != nil {
		return err
	}
	if _, err := temp.Write(data); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	return os.Rename(temp.Name(), output)
}
