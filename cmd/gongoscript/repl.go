package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"text/tabwriter"

	g "github.com/dokedu/gongoscript"
	"github.com/dokedu/gongoscript/internal/syntax"
)

func interactive(f *os.File) bool {
	info, err := f.Stat()
	if err != nil || info.Mode()&os.ModeCharDevice == 0 {
		return false
	}
	devNull, err := os.Stat(os.DevNull)
	return err != nil || !os.SameFile(info, devNull)
}

func repl(rt *g.Runtime, restore string, in io.Reader, out, stderr io.Writer) error {
	var session *g.Session
	if restore != "" {
		data, err := os.ReadFile(restore)
		if err != nil {
			return err
		}
		session, err = rt.RestoreSession(data)
		if err != nil {
			return err
		}
	} else {
		session = rt.Session()
	}
	fmt.Fprintln(out, "Gongoscript — interactive JavaScript")
	scanner := bufio.NewScanner(in)
	scanner.Buffer(nil, 1<<20+2)
	var cell strings.Builder
	var incomplete syntax.IncompleteError
	enc := json.NewEncoder(out)
	for {
		if cell.Len() == 0 {
			fmt.Fprint(out, "> ")
		} else {
			fmt.Fprint(out, "... ")
		}
		if !scanner.Scan() {
			if err := scanner.Err(); err != nil {
				return err
			}
			if cell.Len() != 0 {
				return incomplete
			}
			return nil
		}
		line := scanner.Text()
		if cell.Len() == 0 {
			cmd := strings.TrimSpace(line)
			switch cmd {
			case "":
				continue
			case ".exit":
				return nil
			case ".bindings":
				w := tabwriter.NewWriter(out, 0, 0, 2, ' ', 0)
				for _, b := range session.Bindings() {
					fmt.Fprintf(w, "%s\t%s\n", b.Name, b.Type)
				}
				if err := w.Flush(); err != nil {
					return err
				}
				continue
			}
			if strings.Fields(cmd)[0] == ".save" {
				path := strings.TrimSpace(strings.TrimPrefix(cmd, ".save"))
				if err := saveSession(session, path); err != nil {
					fmt.Fprintln(stderr, err)
				} else {
					fmt.Fprintln(out, "Session saved.")
				}
				continue
			}
		} else {
			cell.WriteByte('\n')
		}
		cell.WriteString(line)
		result, err := session.Eval(context.Background(), cell.String())
		if errors.As(err, &incomplete) {
			continue
		}
		cell.Reset()
		for _, log := range result.Logs {
			fmt.Fprintln(stderr, log)
		}
		if err != nil {
			fmt.Fprintln(stderr, err)
			continue
		}
		if result.Error != nil {
			fmt.Fprintln(stderr, result.Error)
			continue
		}
		switch kind := result.Type; kind {
		case "undefined", "function":
			fmt.Fprintln(out, kind)
		default:
			if err := enc.Encode(result.Value); err != nil {
				return err
			}
		}
	}
}

func saveSession(s *g.Session, path string) error {
	if path == "" {
		return errors.New("usage: .save path")
	}
	data, err := s.Save()
	if err != nil {
		return err
	}
	return os.WriteFile(path, data, 0600)
}
