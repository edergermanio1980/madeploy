package tui

import (
	"context"
	"fmt"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/vitalsoft/madeploy/internal/deploy"
)

// DeployOptions are the decisions taken in the deploy wizard.
type DeployOptions struct {
	OnDrift          string // "", overwrite, ignore
	AllowDestructive bool
	AllowLarge       bool
}

type wizKind int

const (
	wizDeploy wizKind = iota
	wizRollback
)

const (
	stepReview  = "Revisar"
	stepDecide  = "Decidir"
	stepConfirm = "Confirmar"
	stepRun     = "Executar"
)

// wizard is a guided flow: review → (decide) → confirm → run. Every step can
// be left with esc; nothing touches the server before the last confirmation.
type wizard struct {
	kind   wizKind
	title  string
	steps  []string
	step   int
	focus  int
	opt    DeployOptions
	shown  *deploy.Plan
	target deploy.Meta
	input  textinput.Model
	msg    string // inline problem on the current step
}

func (w *wizard) current() string { return w.steps[w.step] }

type choice struct {
	kind  string // radio, toggle, next
	value string
	label string
	help  string
}

func (m model) choices() []choice {
	p := m.wiz.shown
	var cs []choice
	if len(p.Files.Drift) > 0 {
		cs = append(cs,
			choice{"radio", "overwrite", "Sobrescrever com a versão do repositório", "o backup deste deploy guarda a versão manual"},
			choice{"radio", "ignore", "Manter a versão do servidor", "esses arquivos não são tocados e continuam aparecendo como drift"})
	}
	if len(p.Migrations) > 0 {
		cs = append(cs,
			choice{"toggle", "destructive", "Permitir instruções destrutivas", "sem isto, o deploy para antes de mexer no banco se houver DROP ou TRUNCATE"},
			choice{"toggle", "large", "Permitir ALTER em tabela grande", "acima de large_table_rows; prefira gh-ost fora do madeploy"})
	}
	return append(cs, choice{kind: "next", label: "Continuar →"})
}

func (m model) startDeployWizard() (tea.Model, tea.Cmd) {
	if m.running || m.snap == nil || m.snap.Plan == nil {
		return m, nil
	}
	p := m.snap.Plan
	switch {
	case m.snap.Locked:
		m.result, m.resultErr = "lock ativo: outro deploy em andamento ou interrompido (madeploy unlock "+m.env+")", true
		return m, nil
	case p.NoOp():
		m.result, m.resultErr = "nada a fazer: o servidor já está no commit local", false
		return m, nil
	}
	steps := []string{stepReview}
	if len(p.Files.Drift) > 0 || len(p.Migrations) > 0 {
		steps = append(steps, stepDecide)
	}
	m.wiz = &wizard{kind: wizDeploy, title: "Deploy", steps: append(steps, stepConfirm, stepRun), shown: p, input: m.newInput()}
	m.result = ""
	return m, nil
}

func (m model) startRollbackWizard(rel deploy.Meta) (tea.Model, tea.Cmd) {
	if m.running {
		return m, nil
	}
	m.wiz = &wizard{kind: wizRollback, title: "Rollback", steps: []string{stepReview, stepConfirm, stepRun}, target: rel, input: m.newInput()}
	m.result = ""
	return m, nil
}

func (m model) newInput() textinput.Model {
	in := textinput.New()
	in.Placeholder = m.env
	in.Prompt = "› "
	if m.noColor {
		in.SetStyles(textinput.Styles{})
	}
	return in
}

func (m model) onWizardKey(k tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	w := m.wiz
	key := k.String()
	if key == "esc" {
		if w.step == 0 {
			m.wiz = nil
			m.result, m.resultErr = strings.ToLower(w.title)+" cancelado: nada foi feito", false
			return m, nil
		}
		return m.wizBack(), nil
	}
	switch w.current() {
	case stepConfirm:
		if key == "enter" {
			return m.wizSubmit()
		}
		var cmd tea.Cmd
		w.input, cmd = w.input.Update(k)
		w.msg = ""
		return m, cmd
	case stepDecide:
		cs := m.choices()
		switch key {
		case "up", "k":
			w.focus = max(w.focus-1, 0)
		case "down", "j", "tab":
			w.focus = min(w.focus+1, len(cs)-1)
		case "left":
			return m.wizBack(), nil
		case "right":
			return m.wizNext()
		case "space", " ", "enter":
			c := cs[w.focus]
			switch {
			case c.kind == "radio":
				w.opt.OnDrift, w.msg = c.value, ""
			case c.value == "destructive":
				w.opt.AllowDestructive = !w.opt.AllowDestructive
			case c.value == "large":
				w.opt.AllowLarge = !w.opt.AllowLarge
			case c.kind == "next":
				return m.wizNext()
			}
		}
		return m, nil
	}
	switch key { // review
	case "enter", "right":
		return m.wizNext()
	case "left":
		return m.wizBack(), nil
	}
	return m, nil
}

func (m model) wizBack() model {
	w := m.wiz
	if w.step > 0 {
		w.step--
	}
	w.focus, w.msg = 0, ""
	w.input.Blur()
	return m
}

func (m model) wizNext() (tea.Model, tea.Cmd) {
	w := m.wiz
	if w.current() == stepDecide && len(w.shown.Files.Drift) > 0 && w.opt.OnDrift == "" {
		w.msg, w.focus = "escolha o que fazer com os arquivos alterados no servidor", 0
		return m, nil
	}
	w.step++
	w.focus, w.msg = 0, ""
	if w.current() == stepConfirm {
		w.input.Reset()
		return m, w.input.Focus()
	}
	return m, nil
}

func (m model) wizSubmit() (tea.Model, tea.Cmd) {
	w := m.wiz
	if strings.TrimSpace(w.input.Value()) != m.env {
		w.msg = fmt.Sprintf("não confere: digite exatamente %q (esc volta)", m.env)
		w.input.Reset()
		return m, nil
	}
	w.step = len(w.steps) - 1
	m.flow, m.wiz = w, nil
	if w.kind == wizRollback {
		id := w.target.ID
		return m, m.start(func(ctx context.Context) error { return m.act.Rollback(ctx, id, m.emit) })
	}
	shown, opt := w.shown, w.opt
	return m, m.start(func(ctx context.Context) error { return m.act.Deploy(ctx, m.emit, shown, opt) })
}

// stepper: "Deploy  ✓ Revisar ─ ● Decidir ─ ○ Confirmar ─ ○ Executar".
func (m model) stepper(w *wizard, finished, failed bool) string {
	parts := []string{m.paint(w.title, lipgloss.NewStyle().Bold(true)) + "  "}
	for i, s := range w.steps {
		var mark string
		var st lipgloss.Style
		switch {
		case i < w.step || (finished && !failed):
			mark, st = "✓", fg(colGreen)
		case i == w.step && failed:
			mark, st = "✗", fg(colRed).Bold(true)
		case i == w.step:
			mark, st = "●", fg(colAccent).Bold(true)
		default:
			mark, st = "○", fg(colDim)
		}
		sep := ""
		if i > 0 {
			sep = m.paint(" ─ ", fg(colDim))
		}
		parts = append(parts, sep+m.paint(mark+" "+s, st))
	}
	return strings.Join(parts, "")
}

func (m model) wizardBody() string {
	switch m.wiz.current() {
	case stepDecide:
		return m.wizDecide()
	case stepConfirm:
		return m.wizConfirm()
	}
	if m.wiz.kind == wizRollback {
		return m.rollbackReview()
	}
	return m.deployReview()
}

func (m model) kv(b *strings.Builder, k, v string) {
	b.WriteString(fit(fmt.Sprintf("  %-12s %s", k, v), m.w) + "\n")
}

func (m model) deployReview() string {
	s, p := m.snap, m.wiz.shown
	var b strings.Builder
	b.WriteString(m.paint("O que este deploy vai fazer", lipgloss.NewStyle().Bold(true)) + "\n\n")
	m.kv(&b, "de", short(s.State.Commit)+"  implantado "+when(s.State.DeployedAt)+" por "+orDash(s.State.Operator))
	m.kv(&b, "para", short(p.Commit)+"  branch "+p.Branch)
	add, mod, ren := 0, 0, 0
	for _, f := range p.Files.Upload {
		switch f.Status {
		case "A":
			add++
		case "R":
			ren++
		default:
			mod++
		}
	}
	files := fmt.Sprintf("%d novo(s) · %d alterado(s) · %d removido(s)", add, mod, len(p.Files.Delete))
	if ren > 0 {
		files += fmt.Sprintf(" · %d renomeado(s)", ren)
	}
	m.kv(&b, "arquivos", files)
	if n := len(p.Files.Drift); n > 0 {
		m.kv(&b, "drift", m.paint(fmt.Sprintf("%d alterado(s) à mão no servidor: você decide no próximo passo", n), fg(colYellow)))
	}
	if n := len(p.Migrations); n > 0 {
		m.kv(&b, "banco", fmt.Sprintf("%d migração(ões) · backup das tabelas afetadas antes", n))
	} else {
		m.kv(&b, "banco", "sem migrações")
	}
	m.kv(&b, "permissões", fmt.Sprintf("%d ajuste(s)", len(p.Permissions)))
	if hooks := append(append([]string{}, p.BeforeSwitch...), p.AfterSwitch...); len(hooks) > 0 {
		m.kv(&b, "hooks", strings.Join(hooks, " ; "))
	}
	if p.Healthcheck != "" {
		m.kv(&b, "verificação", p.Healthcheck+"  (falhou → volta sozinho)")
	}
	for _, w := range p.Warnings {
		b.WriteString(m.paint(fit("  ! "+w, m.w), fg(colYellow)) + "\n")
	}
	rows := m.allFileRows()
	if len(rows) == 0 {
		return b.String()
	}
	b.WriteString("\n" + m.paint("  lista", fg(colDim)) + "\n")
	limit := max(m.bodyHeight()-strings.Count(b.String(), "\n")-1, 1)
	for i, r := range rows {
		if i == limit-1 && len(rows) > limit {
			b.WriteString(m.paint(fmt.Sprintf("    … e mais %d (lista completa na tela 2)", len(rows)-i), fg(colDim)) + "\n")
			break
		}
		b.WriteString(m.paint(fit("    "+r.kind+" "+r.path, m.w), kindStyle[r.kind]) + "\n")
	}
	return b.String()
}

func (m model) rollbackReview() string {
	t := m.wiz.target
	var b strings.Builder
	b.WriteString(m.paint("O que este rollback vai fazer", lipgloss.NewStyle().Bold(true)) + "\n\n")
	if m.snap.Strategy == "releases" {
		m.kv(&b, "agora", "commit "+short(m.snap.State.Commit))
		m.kv(&b, "volta para", "release "+t.ID+" · commit "+short(t.CommitAfter))
		m.kv(&b, "como", "current passa a apontar para essa release (troca atômica)")
	} else {
		m.kv(&b, "desfaz", "o deploy "+t.ID+" e todos os mais novos")
		m.kv(&b, "código", "volta ao commit "+short(t.CommitBefore))
		m.kv(&b, "como", "restaura os backups dos arquivos, do mais novo ao mais antigo")
	}
	if t.Operator != "" {
		m.kv(&b, "feito por", t.Operator+" em "+when(t.CreatedAt))
	}
	b.WriteString("\n" + m.paint(fit("  O banco NÃO é revertido; os dumps ficam em .madeploy/backups/.", m.w), fg(colYellow)) + "\n")
	return b.String()
}

func (m model) wizDecide() string {
	w, p := m.wiz, m.wiz.shown
	var b strings.Builder
	if n := len(p.Files.Drift); n > 0 {
		b.WriteString(m.paint(fmt.Sprintf("%d arquivo(s) foram alterados direto no servidor", n), lipgloss.NewStyle().Bold(true)) + "\n")
		for i, d := range p.Files.Drift {
			if i == 3 {
				b.WriteString(m.paint(fmt.Sprintf("  … e mais %d (tela 2)", n-3), fg(colDim)) + "\n")
				break
			}
			b.WriteString(m.paint(fit("  ! "+d.Path+"  ("+d.Kind+")", m.w), fg(colYellow)) + "\n")
		}
	}
	cs := m.choices()
	for i, c := range cs {
		if c.kind == "toggle" && (i == 0 || cs[i-1].kind != "toggle") {
			if len(p.Files.Drift) > 0 {
				b.WriteString("\n")
			}
			b.WriteString(m.paint(fmt.Sprintf("%d migração(ões) pendente(s)", len(p.Migrations)), lipgloss.NewStyle().Bold(true)) + "\n")
		}
		if c.kind == "next" || (c.kind == "radio" && i == 0) {
			b.WriteString("\n")
		}
		line := fmt.Sprintf("%s %s", pointer(i == w.focus), c.label)
		switch c.kind {
		case "radio":
			box := "( )"
			if w.opt.OnDrift == c.value {
				box = "(•)"
			}
			line = fmt.Sprintf("%s %s %s", pointer(i == w.focus), box, c.label)
		case "toggle":
			box := "[ ]"
			if (c.value == "destructive" && w.opt.AllowDestructive) || (c.value == "large" && w.opt.AllowLarge) {
				box = "[x]"
			}
			line = fmt.Sprintf("%s %s %s", pointer(i == w.focus), box, c.label)
		}
		st := lipgloss.NewStyle()
		if i == w.focus {
			st = st.Bold(true).Foreground(colAccent)
		}
		b.WriteString(m.paint(fit(line, m.w), st) + "\n")
		if i == w.focus && c.help != "" {
			b.WriteString(m.paint(fit("      "+c.help, m.w), fg(colDim)) + "\n")
		}
	}
	if w.msg != "" {
		b.WriteString("\n" + m.paint(fit(w.msg, m.w), fg(colRed)) + "\n")
	}
	return b.String()
}

func (m model) wizConfirm() string {
	w := m.wiz
	var b strings.Builder
	b.WriteString(m.paint("Confirme", lipgloss.NewStyle().Bold(true)) + "\n\n")
	if w.kind == wizRollback {
		m.kv(&b, "rollback", "para "+w.target.ID+" em "+m.env)
		m.kv(&b, "banco", "não é alterado")
	} else {
		p := w.shown
		m.kv(&b, "deploy", short(p.Commit)+" em "+m.env)
		m.kv(&b, "arquivos", fmt.Sprintf("%d a enviar · %d a remover", len(p.Files.Upload), len(p.Files.Delete)))
		if len(p.Files.Drift) > 0 {
			m.kv(&b, "drift", map[string]string{"overwrite": "sobrescrever", "ignore": "manter a versão do servidor"}[w.opt.OnDrift])
		}
		if len(p.Migrations) > 0 {
			m.kv(&b, "migrações", fmt.Sprintf("%d · destrutivas %s · tabela grande %s", len(p.Migrations), allowed(w.opt.AllowDestructive), allowed(w.opt.AllowLarge)))
		}
	}
	b.WriteString("\nDigite " + m.paint(m.env, lipgloss.NewStyle().Bold(true)) + " para confirmar:\n")
	b.WriteString(w.input.View() + "\n")
	if w.msg != "" {
		b.WriteString(m.paint(fit(w.msg, m.w), fg(colRed)) + "\n")
	}
	return b.String()
}

func allowed(b bool) string {
	if b {
		return "permitidas"
	}
	return "bloqueadas"
}

func (m model) wizardFooter() string {
	switch m.wiz.current() {
	case stepDecide:
		return "↑↓ escolher · espaço/enter marcar · → continuar · ← voltar · esc voltar"
	case stepConfirm:
		return "enter confirma · esc voltar"
	}
	if m.wiz.step == 0 {
		return "enter continuar · esc cancelar · nada muda no servidor até confirmar"
	}
	return "enter continuar · ← voltar · esc voltar"
}
