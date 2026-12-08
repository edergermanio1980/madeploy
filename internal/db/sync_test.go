package db

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/vitalsoft/madeploy/internal/remote"
)

func TestReadDump(t *testing.T) {
	dump := "/*!999999\\- enable the sandbox mode */ \n" +
		"-- MySQL dump; x\n\n" +
		"SET @@SESSION.SQL_LOG_BIN= 0;\n" +
		"SET @@GLOBAL.GTID_PURGED=/*!80000 '+'*/ 'a:1-2,\nb:3';\n" +
		"CREATE TABLE `a` (\n  `id` int\n);\n" +
		"INSERT INTO `a` VALUES ('x;y -- DEFINER=`app`@`%` \\n');\n" +
		"DELIMITER ;;\n" +
		"/*!50003 CREATE*/ /*!50017 DEFINER=`app`@`%`*/ /*!50003 TRIGGER t BEFORE INSERT ON a FOR EACH ROW BEGIN\n-- nota;\nSET NEW.id = 1;\nEND */;;\n" +
		"DELIMITER ;\n" +
		"-- Dump completed\n"
	var got []string
	if err := readDump(strings.NewReader(dump), func(s string) error { got = append(got, s); return nil }); err != nil {
		t.Fatal(err)
	}
	want := []string{
		"CREATE TABLE `a` (\n  `id` int\n)",
		"INSERT INTO `a` VALUES ('x;y -- DEFINER=`app`@`%` \\n')",
		"/*!50003 CREATE*/ /*!50017 */ /*!50003 TRIGGER t BEFORE INSERT ON a FOR EACH ROW BEGIN\n-- nota;\nSET NEW.id = 1;\nEND */",
	}
	if !slices.Equal(got, want) {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestReadDumpRejects(t *testing.T) {
	for name, in := range map[string]string{
		"outro banco":          "USE `sisvita`;\n",
		"create database":      "CREATE DATABASE /*!32312 IF NOT EXISTS*/ `x`;\n",
		"instrução incompleta": "INSERT INTO a VALUES (1)",
	} {
		if err := readDump(strings.NewReader(in), func(string) error { return nil }); err == nil {
			t.Errorf("%s: esperava erro", name)
		}
	}
}

// The pipeline must report a mysqldump failure even though gzip succeeds.
func TestStreamDumpCmdExitCode(t *testing.T) {
	bin := t.TempDir()
	for _, tt := range []struct {
		script string
		ok     bool
	}{{"echo ok", true}, {"echo parcial; echo quebrou >&2; exit 3", false}} {
		if err := os.WriteFile(filepath.Join(bin, "mysqldump"), []byte("#!/bin/sh\n"+tt.script+"\n"), 0o755); err != nil {
			t.Fatal(err)
		}
		cnf := filepath.Join(bin, "my.cnf")
		if err := os.WriteFile(cnf, nil, 0o600); err != nil {
			t.Fatal(err)
		}
		t.Setenv("PATH", bin+string(os.PathListSeparator)+os.Getenv("PATH"))
		_, err := remote.Run(t.Context(), remote.Local{}, streamDumpCmd(cnf, "x"))
		if (err == nil) != tt.ok {
			t.Errorf("%s: err = %v", tt.script, err)
		}
		if err != nil && !strings.Contains(err.Error(), "quebrou") {
			t.Errorf("stderr perdido: %v", err)
		}
		if _, err := os.Stat(cnf); err == nil {
			t.Error("credenciais ficaram no servidor")
		}
	}
}
