package main

import (
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/vitalsoft/madeploy/internal/db"
)

type syncPair struct {
	conn     string
	src, dst *db.Session
	ignore   []string
}

func (p syncPair) close() {
	p.src.Close()
	p.dst.Close()
}

func dbSyncCmd(conn *string) *cobra.Command {
	return &cobra.Command{
		Use:   "sync <ambiente>",
		Short: "Copia o banco do ambiente (esquema e dados) para o banco local de databases.<conn>.local",
		Long: "Sentido único: ambiente → local. O banco do ambiente só é lido.\n" +
			"As tabelas locais de mesmo nome são substituídas; as que só existem no local ficam.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			a, err := connect(args[0])
			if err != nil {
				return err
			}
			defer a.close()
			names, err := syncNames(a, *conn)
			if err != nil {
				return err
			}
			pairs, err := openPairs(cmd, a, names)
			defer func() {
				for _, p := range pairs {
					p.close()
				}
			}()
			if err != nil {
				return err
			}
			fmt.Fprintln(os.Stderr, "Os dados reais do ambiente (inclusive de pacientes) vão para esta máquina:")
			for _, p := range pairs {
				fmt.Fprintf(os.Stderr, "  %s → %s\n", p.src.Conn, p.dst.Conn)
				if len(p.ignore) > 0 {
					fmt.Fprintf(os.Stderr, "    ignoradas: %s\n", strings.Join(p.ignore, ", "))
				}
			}
			if err := confirm(a.env, "SUBSTITUIR os bancos locais pelos dados de "+a.env); err != nil {
				return err
			}
			for _, p := range pairs {
				start := time.Now()
				fmt.Fprintf(os.Stderr, "%s: copiando...\n", p.conn)
				if err := db.Sync(cmd.Context(), a.host, p.src, p.dst, a.d.MD(), p.ignore, a.cfg.Databases[p.conn].DumpOptions); err != nil {
					return fmt.Errorf("%s: %w", p.conn, err)
				}
				fmt.Fprintf(os.Stderr, "%s: sincronizado em %s\n", p.conn, time.Since(start).Round(time.Second))
			}
			return nil
		},
	}
}

// syncNames keeps the connections that have a local target.
func syncNames(a *app, conn string) ([]string, error) {
	all, err := connsFlag(a, conn)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, n := range all {
		if a.cfg.Databases[n].Local != nil {
			names = append(names, n)
		}
	}
	if len(names) == 0 {
		return nil, configError{errors.New("nenhum banco local configurado: defina databases.<conexão>.local (docs/config.md)")}
	}
	return names, nil
}

// openPairs connects to everything before anything changes. Connections that
// share source and target are copied once, with their ignore lists merged; two sources into one target is an error.
func openPairs(cmd *cobra.Command, a *app, names []string) (pairs []syncPair, err error) {
	sources := map[string]string{} // local target → source
	index := map[string]int{}      // local target → position in pairs
	for _, n := range names {
		src, err := open(cmd, a, n)
		if err != nil {
			return pairs, err
		}
		dst, err := db.OpenLocal(cmd.Context(), n, *a.cfg.Databases[n].Local)
		if err != nil {
			src.Close()
			return pairs, err
		}
		p := syncPair{conn: n, src: src, dst: dst, ignore: a.cfg.Databases[n].Local.Ignore}
		if err := db.CheckDistinct(cmd.Context(), src, dst); err != nil {
			p.close()
			return pairs, err
		}
		from := fmt.Sprintf("%s:%d/%s", src.Conn.Host, src.Conn.Port, src.Conn.DB)
		to := fmt.Sprintf("%s:%d/%s", dst.Conn.Host, dst.Conn.Port, dst.Conn.DB)
		prev, seen := sources[to]
		if !seen {
			sources[to], index[to] = from, len(pairs)
			pairs = append(pairs, p)
			continue
		}
		p.close()
		if prev != from {
			return pairs, configError{fmt.Errorf("%s: o banco local %s já recebe %s", n, to, prev)}
		}
		first := &pairs[index[to]]
		first.ignore = mergeTables(first.ignore, p.ignore)
	}
	return pairs, nil
}

// mergeTables returns a new list: a followed by what only b has.
func mergeTables(a, b []string) []string {
	out := slices.Clone(a)
	for _, t := range b {
		if !slices.Contains(out, t) {
			out = append(out, t)
		}
	}
	return out
}
