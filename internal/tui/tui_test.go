package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/vitalsoft/madeploy/internal/deploy"
	"github.com/vitalsoft/madeploy/internal/files"
	"github.com/vitalsoft/madeploy/internal/perms"
)

type fake struct {
	deploys   int
	opt       DeployOptions
	rollbacks []string
}

func (f *fake) actions() Actions {
	return Actions{
		Load: func(context.Context) (Snapshot, error) {
			return Snapshot{
				Env: "production", SSH: "sisvita-prod", Path: "/var/www/sisvita", Strategy: "releases",
				Plan: &deploy.Plan{Commit: "5d7ed2faf0aa", Branch: "main",
					Files: files.Delta{
						Upload: []files.FileChange{{Status: "A", Path: "app/control/AgendaForm.php"}, {Status: "M", Path: "index.php"}},
						Delete: []string{"lib/old.js"},
						Drift:  []files.Drift{{Path: "menu.xml", Kind: "modified"}},
					},
					Migrations:  []string{"sisvita: migrations/1_x.sql (pending)"},
					Permissions: []perms.Op{{Desc: "chmod 0644 em 2 arquivo(s)"}}},
				State:    deploy.State{Commit: "510230a327bb", Operator: "eder@mac", DeployedAt: time.Date(2026, 11, 18, 9, 0, 0, 0, time.UTC)},
				DB:       []ConnDiff{{Conn: "sisvita", Stmts: []Stmt{{SQL: "ALTER TABLE `pessoa` DROP COLUMN `senha`", Level: "destructive", Reasons: []string{"DROP COLUMN"}}}}},
				Releases: []deploy.Meta{{ID: "20261118-100000.000", Current: true}, {ID: "20261117-100000.000"}},
			}, nil
		},
		FileDiff: func(_ context.Context, p string) (string, error) {
			return strings.Join(LineDiff("a\nb\n", "a\nc\n"), "\n"), nil
		},
		Deploy: func(_ context.Context, emit deploy.Emitter, shown *deploy.Plan, opt DeployOptions) error {
			f.deploys++
			f.opt = opt
			return nil
		},
		Rollback: func(_ context.Context, id string, emit deploy.Emitter) error {
			f.rollbacks = append(f.rollbacks, id)
			return nil
		},
	}
}

// drive applies a message and runs the returned command once (synchronously).
func drive(t *testing.T, m tea.Model, msg tea.Msg) tea.Model {
	t.Helper()
	m, cmd := m.Update(msg)
	if cmd != nil {
		if out := cmd(); out != nil {
			if _, quit := out.(tea.QuitMsg); !quit {
				m, _ = m.Update(out)
			}
		}
	}
	return m
}

func key(s string) tea.KeyPressMsg {
	switch s {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	}
	r := []rune(s)[0]
	return tea.KeyPressMsg{Code: r, Text: s}
}

func typeText(m tea.Model, s string) tea.Model {
	for _, r := range s {
		m, _ = m.Update(tea.KeyPressMsg{Code: r, Text: string(r)})
	}
	return m
}

func screen(m tea.Model) string { return m.(model).render() }

func checkSize(t *testing.T, m tea.Model, w, h int) {
	t.Helper()
	lines := strings.Split(screen(m), "\n")
	if len(lines) > h {
		t.Fatalf("%d linhas > %d:\n%s", len(lines), h, screen(m))
	}
	for i, l := range lines {
		if lipgloss.Width(l) > w {
			t.Fatalf("linha %d com %d colunas > %d: %q", i, lipgloss.Width(l), w, l)
		}
	}
}

func newTest(t *testing.T) (*fake, tea.Model) {
	t.Setenv("NO_COLOR", "1")
	f := &fake{}
	var m tea.Model = newModel(context.Background(), "production", f.actions(), &sender{})
	m = drive(t, m, m.Init()())
	m, _ = m.Update(tea.WindowSizeMsg{Width: 80, Height: 24})
	return f, m
}

func TestScreensFit80x24WithoutColor(t *testing.T) {
	_, m := newTest(t)
	for i := 1; i <= 6; i++ {
		m = drive(t, m, key(string(rune('0'+i))))
		checkSize(t, m, 80, 24)
		if strings.Contains(screen(m), "\x1b[") {
			t.Fatalf("tela %d com cor apesar de NO_COLOR", i)
		}
	}
	m = drive(t, m, key("?"))
	checkSize(t, m, 80, 24)
	if !strings.Contains(screen(m), "Assistentes") {
		t.Fatal("ajuda não abriu")
	}
	m = drive(t, m, key("x")) // any key closes help
	m = drive(t, m, key("1"))
	for _, k := range []string{"d", "enter", "space", "right"} { // review, decide, confirm
		m = drive(t, m, key(k))
		checkSize(t, m, 80, 24)
	}
	for _, w := range []int{60, 100} { // header and wizard degrade on other widths
		m, _ = m.Update(tea.WindowSizeMsg{Width: w, Height: 24})
		checkSize(t, m, w, 24)
	}
}

func TestDashboardAndFiles(t *testing.T) {
	_, m := newTest(t)
	s := screen(m)
	for _, want := range []string{"510230a327", "1 a remover", "alterado(s) à mão", "1 instrução(ões) destrutiva(s)", "releases", "▲ drift no servidor", "Próximo passo"} {
		if !strings.Contains(s, want) {
			t.Fatalf("painel sem %q:\n%s", want, s)
		}
	}
	m = drive(t, m, key("2"))
	s = screen(m)
	for _, want := range []string{"! menu.xml", "A app/control/AgendaForm.php", "M index.php", "D lib/old.js"} {
		if !strings.Contains(s, want) {
			t.Fatalf("arquivos sem %q:\n%s", want, s)
		}
	}
	m = drive(t, m, key("/"))
	m = typeText(m, "agenda")
	m = drive(t, m, key("enter"))
	if s = screen(m); strings.Contains(s, "index.php") || !strings.Contains(s, "AgendaForm") {
		t.Fatalf("filtro não aplicado:\n%s", s)
	}
	m = drive(t, m, key("enter")) // diff of the selected file
	if s = screen(m); !strings.Contains(s, "-b") || !strings.Contains(s, "+c") {
		t.Fatalf("diff não exibido:\n%s", s)
	}
	m = drive(t, m, key("esc"))
	if strings.Contains(screen(m), "+c") {
		t.Fatal("esc deveria fechar o diff")
	}
	m = drive(t, m, key("3"))
	m = drive(t, m, key("enter"))
	if s = screen(m); !strings.Contains(s, "DESTRUCTIVE") || !strings.Contains(s, "DROP COLUMN `senha`") {
		t.Fatalf("SQL completo não exibido:\n%s", s)
	}
}

func TestDeployWizard(t *testing.T) {
	f, m := newTest(t)
	m = drive(t, m, key("d"))
	if s := screen(m); !strings.Contains(s, "● Revisar") || !strings.Contains(s, "O que este deploy vai fazer") || !strings.Contains(s, "1 novo(s) · 1 alterado(s) · 1 removido(s)") {
		t.Fatalf("revisão:\n%s", s)
	}
	m = drive(t, m, key("enter")) // → Decidir (há drift e migração)
	if s := screen(m); !strings.Contains(s, "● Decidir") || !strings.Contains(s, "! menu.xml") {
		t.Fatalf("decisão:\n%s", s)
	}
	m = drive(t, m, key("right")) // drift sem escolha não avança
	if s := screen(m); !strings.Contains(s, "escolha o que fazer") || m.(model).wiz.current() != stepDecide {
		t.Fatalf("avançou sem decidir o drift:\n%s", s)
	}
	m = drive(t, m, key("space")) // (•) sobrescrever
	for range 4 {
		m = drive(t, m, key("down"))
	}
	m = drive(t, m, key("enter")) // "Continuar →"
	if s := screen(m); !strings.Contains(s, "● Confirmar") || !strings.Contains(s, "drift        sobrescrever") {
		t.Fatalf("confirmação:\n%s", s)
	}
	m = typeText(m, "prod")
	m = drive(t, m, key("enter"))
	if s := screen(m); f.deploys != 0 || !strings.Contains(s, "não confere") || m.(model).wiz == nil {
		t.Fatalf("confirmação errada deveria ficar no passo:\n%s", s)
	}
	m = typeText(m, "production")
	m, cmd := m.Update(key("enter"))
	if mm := m.(model); mm.screen != scrExec || !mm.running || mm.wiz != nil {
		t.Fatal("deveria ir para a execução")
	}
	m, _ = m.Update(eventMsg(deploy.Event{Time: time.Now(), Step: "upload", Level: "info", Msg: "início"}))
	m, _ = m.Update(eventMsg(deploy.Event{Time: time.Now(), Step: "upload", Level: "done", Msg: "ok", Duration: "1s"}))
	m, _ = m.Update(eventMsg(deploy.Event{Time: time.Now(), Step: "switch", Level: "info", Msg: "início"}))
	s := screen(m)
	if !strings.Contains(s, "● Executar") || !strings.Contains(s, "✓ upload") || !strings.Contains(s, "> switch") || !strings.Contains(s, "1/2 etapas") {
		t.Fatalf("progresso:\n%s", s)
	}
	m = drive(t, m, cmd())
	if f.deploys != 1 || f.opt.OnDrift != "overwrite" || f.opt.AllowDestructive || m.(model).running || !strings.Contains(screen(m), "concluído") {
		t.Fatalf("deploy: %d %+v\n%s", f.deploys, f.opt, screen(m))
	}
	if !strings.Contains(screen(m), "✓ Executar") {
		t.Fatalf("stepper deveria marcar a execução concluída:\n%s", screen(m))
	}
}

func TestWizardEscGoesBackThenCancels(t *testing.T) {
	f, m := newTest(t)
	m = drive(t, m, key("d"))
	m = drive(t, m, key("enter"))
	m = drive(t, m, key("esc"))
	if m.(model).wiz == nil || m.(model).wiz.current() != stepReview {
		t.Fatal("esc deveria voltar um passo")
	}
	m = drive(t, m, key("esc"))
	if m.(model).wiz != nil || f.deploys != 0 || !strings.Contains(screen(m), "cancelado") {
		t.Fatalf("esc no primeiro passo deveria cancelar:\n%s", screen(m))
	}
}

func TestRollbackWizard(t *testing.T) {
	f, m := newTest(t)
	m = drive(t, m, key("6"))
	m = drive(t, m, key("enter")) // current release: nothing to do
	if m.(model).wiz != nil {
		t.Fatal("não deveria oferecer rollback para a release atual")
	}
	m = drive(t, m, key("down"))
	m = drive(t, m, key("enter"))
	if s := screen(m); !strings.Contains(s, "Rollback") || !strings.Contains(s, "20261117-100000.000") || !strings.Contains(s, "banco NÃO") {
		t.Fatalf("revisão do rollback:\n%s", s)
	}
	m = drive(t, m, key("enter"))
	m = typeText(m, "production")
	m, cmd := m.Update(key("enter"))
	drive(t, m, cmd())
	if len(f.rollbacks) != 1 || f.rollbacks[0] != "20261117-100000.000" {
		t.Fatalf("rollback: %v", f.rollbacks)
	}
}

func TestLockedEnvironmentRefusesWizard(t *testing.T) {
	_, m := newTest(t)
	mm := m.(model)
	mm.snap.Locked = true
	m = drive(t, mm, key("d"))
	if m.(model).wiz != nil || !strings.Contains(screen(m), "lock ativo") {
		t.Fatalf("lock ativo deveria impedir o assistente:\n%s", screen(m))
	}
}

func TestCancelIsBetweenSteps(t *testing.T) {
	_, m := newTest(t)
	mm := m.(model)
	cancelled := false
	mm.running, mm.cancel = true, func() { cancelled = true }
	m, _ = mm.Update(key("c"))
	if !cancelled || !strings.Contains(screen(m), "antes da próxima etapa") {
		t.Fatal("c deveria pedir cancelamento entre etapas")
	}
	if _, cmd := m.Update(key("q")); cmd != nil {
		t.Fatal("q não pode sair no meio de um deploy")
	}
}

func TestLineDiff(t *testing.T) {
	if got := strings.Join(LineDiff("a\nb\nc\n", "a\nx\nc\nd\n"), "|"); got != " a|-b|+x| c|+d" {
		t.Fatalf("diff: %s", got)
	}
}

func TestPickEnv(t *testing.T) {
	t.Setenv("NO_COLOR", "1")
	if got, _ := PickEnv(context.Background(), []EnvChoice{{Name: "production"}}); got != "production" {
		t.Fatalf("um ambiente só deveria ser escolhido direto: %q", got)
	}
	var p tea.Model = picker{choices: []EnvChoice{{Name: "production", SSH: "prod", Path: "/var/www/html", Strategy: "inplace", Branch: "main"}, {Name: "staging", SSH: "stg", Path: "/srv/app"}}, w: 80, noColor: true}
	if s := p.(picker).render(); !strings.Contains(s, "› 1  production  inplace") || !strings.Contains(s, "stg:/srv/app") {
		t.Fatalf("seletor:\n%s", s)
	}
	p, _ = p.Update(key("down"))
	p, cmd := p.Update(key("enter"))
	if p.(picker).chosen != "staging" || cmd == nil {
		t.Fatalf("enter deveria escolher staging: %q", p.(picker).chosen)
	}
	p, _ = picker{choices: p.(picker).choices}.Update(key("1"))
	if p.(picker).chosen != "production" {
		t.Fatal("1 deveria escolher o primeiro ambiente")
	}
	p, _ = picker{choices: p.(picker).choices}.Update(key("q"))
	if p.(picker).chosen != "" {
		t.Fatal("q não escolhe nada")
	}
}

// Colored output must respect the width too (styles add escapes, not columns).
func TestColoredScreensFit(t *testing.T) {
	_, m := newTest(t)
	mm := m.(model)
	mm.noColor = false
	m = mm
	for _, w := range []int{60, 80, 120} {
		m, _ = m.Update(tea.WindowSizeMsg{Width: w, Height: 24})
		for _, k := range []string{"1", "2", "3", "4", "5", "6", "down", "enter", "esc", "1", "d", "enter", "space", "right"} {
			m = drive(t, m, key(k))
			checkSize(t, m, w, 24)
		}
		for range 3 {
			m = drive(t, m, key("esc"))
		}
	}
}
