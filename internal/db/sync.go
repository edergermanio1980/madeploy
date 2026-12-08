package db

import (
	"bufio"
	"compress/gzip"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"path"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/vitalsoft/madeploy/internal/config"
	"github.com/vitalsoft/madeploy/internal/remote"
)

// OpenLocal connects to the developer's database (databases.<conn>.local).
// The password comes from MADEPLOY_LOCAL_<CONN>_PASS: the production overrides
// (MADEPLOY_<CONN>_*) are deliberately not read here.
func OpenLocal(ctx context.Context, conn string, l config.LocalDatabase) (*Session, error) {
	c := Conn{Name: conn + " local", Type: "mysql", Host: l.Host, Port: l.Port, DB: l.Name, User: l.User, Pass: os.Getenv(LocalPassEnv(conn))}
	s := &Session{Conn: c, Addr: net.JoinHostPort(c.Host, strconv.Itoa(c.Port))}
	if err := s.connect(ctx); err != nil {
		return nil, fmt.Errorf("%w (o banco precisa existir; a senha vem de %s)", err, LocalPassEnv(conn))
	}
	return s, nil
}

// LocalPassEnv names the variable holding the local password of conn.
func LocalPassEnv(conn string) string {
	return "MADEPLOY_LOCAL_" + strings.ToUpper(strings.ReplaceAll(conn, "-", "_")) + "_PASS"
}

// CheckDistinct refuses a "local" address that is really the source server,
// e.g. an SSH tunnel to production left open on 127.0.0.1.
func CheckDistinct(ctx context.Context, src, dst *Session) error {
	a, err := serverIdentity(ctx, src.DB)
	if err != nil {
		return err
	}
	b, err := serverIdentity(ctx, dst.DB)
	if err != nil {
		return err
	}
	if a == b {
		return fmt.Errorf("%s é o mesmo servidor MySQL de %s: nada foi alterado", dst.Conn, src.Conn)
	}
	return nil
}

func serverIdentity(ctx context.Context, db *sql.DB) (string, error) {
	rows, err := db.QueryContext(ctx, "SHOW VARIABLES WHERE Variable_name IN ('hostname','port','datadir','server_uuid','server_uid')")
	if err != nil {
		return "", fmt.Errorf("identificando o servidor: %w", err)
	}
	defer rows.Close()
	var id strings.Builder
	for rows.Next() {
		var k, v string
		if err := rows.Scan(&k, &v); err != nil {
			return "", err
		}
		fmt.Fprintf(&id, "%s=%s\n", k, v)
	}
	return id.String(), rows.Err()
}

// Sync replaces the tables, views, triggers and routines of dst with those of src.
// The dump is fully downloaded and verified before dst is touched; src is only read.
// Objects that exist only in dst are kept, and so are the ignored tables.
func Sync(ctx context.Context, h remote.Host, src, dst *Session, remoteDir string, ignore, extra []string) (err error) {
	f, err := os.CreateTemp("", "madeploy-sync-*.sql.gz") // 0600: patient data
	if err != nil {
		return err
	}
	defer func() {
		f.Close()
		err = errors.Join(err, os.Remove(f.Name()))
	}()

	cnf := path.Join(remoteDir, ".my-"+randHex()+".cnf")
	// covers a cancelled dump, when the shell trap may not run
	defer func() {
		cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
		defer cancel()
		if _, rerr := remote.Run(cctx, h, remote.Cmd("rm", "-f", cnf)); rerr != nil {
			err = errors.Join(err, fmt.Errorf("apague %s no servidor: %w", cnf, rerr))
		}
	}()
	if err := h.WriteFile(cnf, []byte(MyCnf(src.Conn)), 0o600); err != nil {
		return fmt.Errorf("gravando credenciais temporárias: %w", err)
	}
	opts := slices.Clone(extra)
	for _, t := range ignore {
		opts = append(opts, "--ignore-table="+src.Conn.DB+"."+t)
	}
	if err := h.Stream(ctx, streamDumpCmd(cnf, src.Conn.DB, opts...), nil, f); err != nil {
		return fmt.Errorf("dump: %w", err)
	}
	if err := eachStatement(f, func(string) error { return nil }); err != nil {
		return fmt.Errorf("dump recusado, banco local intacto: %w", err)
	}

	conn, err := dst.DB.Conn(ctx) // the dump relies on session variables
	if err != nil {
		return err
	}
	defer conn.Close()
	err = eachStatement(f, func(st string) error {
		_, err := conn.ExecContext(ctx, st)
		if err != nil {
			return fmt.Errorf("em %.80q: %w", st, err)
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("banco local ficou incompleto, rode de novo: %w", err)
	}
	return nil
}

// streamDumpCmd writes the gzipped dump to stdout (nothing lands on the server's
// disk) and exits with mysqldump's status, which a plain pipe would hide.
func streamDumpCmd(cnf, db string, extra ...string) string {
	args := []string{"mysqldump", "--defaults-extra-file=" + cnf, "--single-transaction", "--quick", "--hex-blob", "--no-tablespaces", "--triggers", "--routines"}
	args = append(append(args, extra...), db)
	return "trap " + remote.Quote("rm -f "+remote.Quote(cnf)) + " EXIT; exec 4>&1; " +
		"rc=$( { { " + remote.Cmd(args...) + "; echo $? >&3; } | gzip >&4; } 3>&1 ); exit $rc"
}

func eachStatement(f io.ReadSeeker, fn func(string) error) error {
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return err
	}
	zr, err := gzip.NewReader(f)
	if err != nil {
		return err
	}
	return readDump(zr, fn)
}

var (
	definerRe  = regexp.MustCompile("DEFINER\\s*=\\s*`[^`]*`@`[^`]*`")
	skipStmtRe = regexp.MustCompile(`^SET @@(GLOBAL\.GTID_PURGED|SESSION\.SQL_LOG_BIN)|^SET @MYSQLDUMP_TEMP_LOG_BIN`) // need SUPER
	otherDBRe  = regexp.MustCompile(`(?i)^(USE|(CREATE|DROP|ALTER) DATABASE|/\*!\d+ (CREATE|DROP|ALTER) DATABASE)\b`)
)

// readDump streams mysqldump output statement by statement. Unlike SplitSQL it
// never holds the whole file: mysqldump escapes newlines inside strings, so a
// statement ends exactly where a line ends with the delimiter.
// DEFINERs are dropped because the production users do not exist locally.
func readDump(r io.Reader, fn func(string) error) error {
	br := bufio.NewReaderSize(r, 1<<20)
	delim, buf := ";", strings.Builder{}
	for {
		line, err := br.ReadString('\n')
		if err != nil && err != io.EOF {
			return err
		}
		eof := err == io.EOF
		trimmed := strings.TrimRight(line, " \r\n")
		switch {
		case buf.Len() == 0 && (trimmed == "" || strings.HasPrefix(trimmed, "--") || strings.Contains(trimmed, `999999\-`) && strings.HasPrefix(trimmed, "/*")):
		case buf.Len() == 0 && strings.HasPrefix(trimmed, "DELIMITER "):
			delim = strings.TrimPrefix(trimmed, "DELIMITER ")
		case strings.HasSuffix(trimmed, delim):
			buf.WriteString(strings.TrimSuffix(trimmed, delim))
			st := strings.TrimSpace(buf.String())
			buf.Reset()
			if err := emitStatement(st, fn); err != nil {
				return err
			}
		default:
			buf.WriteString(line)
		}
		if eof {
			break
		}
	}
	if buf.Len() > 0 {
		return fmt.Errorf("dump truncado em %.80q", buf.String())
	}
	return nil
}

func emitStatement(st string, fn func(string) error) error {
	if st == "" || skipStmtRe.MatchString(st) {
		return nil
	}
	if otherDBRe.MatchString(st) {
		return fmt.Errorf("o dump troca de banco (%.60q): revise dump_options", st)
	}
	if !strings.HasPrefix(st, "INSERT ") {
		st = definerRe.ReplaceAllString(st, "")
	}
	return fn(st)
}
