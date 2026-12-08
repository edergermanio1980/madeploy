//go:build integration

package integration

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func TestDBSync(t *testing.T) {
	e := setup(t)
	local := e.id + "-local"
	t.Cleanup(func() { _ = exec.Command("docker", "rm", "-f", "-v", local).Run() })
	sh(t, "docker", "run", "-d", "--name", local, "-e", "MYSQL_ROOT_PASSWORD=root", "-e", "MYSQL_DATABASE=dev",
		"-e", "MYSQL_USER=dev", "-e", "MYSQL_PASSWORD=dev-pw", "-p", "127.0.0.1::3306", "mysql:8.0", "--log-bin-trust-function-creators=1")
	localSQL := func(q string) string {
		t.Helper()
		return sh(t, "docker", "exec", "-e", "MYSQL_PWD=dev-pw", local, "mysql", "-h127.0.0.1", "-udev", "-N", "-B", "dev", "-e", q)
	}
	waitFor(t, "mysql local", func() bool {
		return exec.Command("docker", "exec", local, "mysql", "-h127.0.0.1", "-udev", "-pdev-pw", "dev", "-e", "SELECT 1").Run() == nil
	})
	localSQL("CREATE TABLE so_local (id int); CREATE TABLE pessoa (velha int)")
	e.sql("CREATE TABLE bin (id int PRIMARY KEY, b blob, t text CHARACTER SET utf8mb4); " +
		"INSERT INTO bin VALUES (1, 0x00FF270A5C3B, 'ção; \\n''x'' 😀'); " +
		"CREATE DEFINER='app'@'%' VIEW vw_app AS SELECT id FROM pessoa;\nDELIMITER //\n" +
		"CREATE DEFINER='app'@'%' TRIGGER bin_bi BEFORE INSERT ON bin FOR EACH ROW BEGIN SET NEW.id = NEW.id; SET NEW.t = 'trg'; END//\n")

	mustContain(t, e.expectExit(4, "db", "sync", "it", "--yes"), "nenhum banco local configurado")

	cfg := filepath.Join(e.repo, "madeploy.yaml")
	raw, err := os.ReadFile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	target := "local: {port: " + portOf(t, local, "3306") + ", name: dev, user: dev}, "
	with := strings.NewReplacer("{config: app/config/sisvita.php, ", "{"+target+"config: app/config/sisvita.php, ",
		"{config: app/config/permission.php, ", "{"+target+"config: app/config/permission.php, ").Replace(string(raw))
	put(t, e.repo, "madeploy.yaml", with)

	mustContain(t, e.expectExit(1, "db", "sync", "it", "--yes"), "MADEPLOY_LOCAL_PERMISSION_PASS")
	t.Setenv("MADEPLOY_LOCAL_SISVITA_PASS", "dev-pw")
	t.Setenv("MADEPLOY_LOCAL_PERMISSION_PASS", "dev-pw")
	mustContain(t, e.expectExit(3, "db", "sync", "it"), "SUBSTITUIR")
	if got := localSQL("SHOW COLUMNS FROM pessoa"); !strings.HasPrefix(got, "velha") {
		t.Fatalf("banco local alterado sem confirmação: %s", got)
	}

	// the client in the target image is MariaDB's: same TLS flag as production backups
	for range 2 { // idempotent
		out := e.ok("db", "sync", "it", "--yes", "--conn", "sisvita")
		mustContain(t, out, "sincronizado")
		if strings.Contains(out, "s3cret") || strings.Contains(out, "dev-pw") {
			t.Fatal("senha na saída")
		}
	}
	const q = "SELECT HEX(b), HEX(t) FROM bin"
	if got, want := localSQL(q), e.sql(q); got != want {
		t.Fatalf("dados diferentes: %q × %q", got, want)
	}
	if got := localSQL("SELECT nome FROM vw_pessoas"); got != "Fulano" {
		t.Fatalf("view: %q", got)
	}
	localSQL("SELECT * FROM vw_app; INSERT INTO bin VALUES (2, '', 'x'); SELECT * FROM so_local")
	if got := localSQL("SELECT t FROM bin WHERE id = 2"); got != "trg" {
		t.Fatalf("trigger: %q", got)
	}
	if got := e.sql("SELECT COUNT(*) FROM bin"); got != "1" {
		t.Fatalf("produção alterada: %s", got)
	}
	if got := e.server("find /var/www/html/.madeploy -name '.my-*'"); got != "" {
		t.Fatalf("credenciais no servidor: %s", got)
	}

	t.Log("ignore: tabela fora da cópia, listas somadas entre conexões do mesmo banco")
	ign := strings.Replace(with, target+"config: app/config/sisvita.php", strings.Replace(target, "user: dev", "user: dev, ignore: [bin]", 1)+"config: app/config/sisvita.php", 1)
	ign = strings.Replace(ign, target+"config: app/config/permission.php", strings.Replace(target, "user: dev", "user: dev, ignore: [system_group]", 1)+"dump_options: [--skip-ssl-verify-server-cert], config: app/config/permission.php", 1)
	put(t, e.repo, "madeploy.yaml", ign)
	localSQL("DELETE FROM system_group; DELETE FROM pessoa")
	mustContain(t, e.ok("db", "sync", "it", "--yes"), "ignoradas: system_group, bin")
	if got := localSQL("SELECT (SELECT COUNT(*) FROM bin), (SELECT COUNT(*) FROM system_group), (SELECT COUNT(*) FROM pessoa)"); got != "2\t0\t1" {
		t.Fatalf("ignore: %q", got)
	}

	t.Log("falha do dump não toca no local; host não-local é recusado")
	put(t, e.repo, "madeploy.yaml", strings.ReplaceAll(with, "--skip-ssl-verify-server-cert", "--opcao-inexistente"))
	mustContain(t, e.expectExit(1, "db", "sync", "it", "--yes", "--conn", "sisvita"), "dump")
	if got := localSQL("SELECT COUNT(*) FROM bin"); got != "2" {
		t.Fatalf("local alterado por dump que falhou: %s", got)
	}
	put(t, e.repo, "madeploy.yaml", strings.ReplaceAll(with, "local: {", "local: {host: db, "))
	mustContain(t, e.expectExit(4, "db", "sync", "it", "--yes"), "não é desta máquina")
}
