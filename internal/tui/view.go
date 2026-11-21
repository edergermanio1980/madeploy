package tui

import (
	"fmt"
	"image/color"
	"strings"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

var (
	colGreen  = lipgloss.Color("2")
	colYellow = lipgloss.Color("3")
	colRed    = lipgloss.Color("1")
	colDim    = lipgloss.Color("8")
	colAccent = lipgloss.Color("6")
)

// paint styles s unless NO_COLOR is set.
func (m model) paint(s string, st lipgloss.Style) string {
	if m.noColor {
		return s
	}
	return st.Render(s)
}

func fg(c color.Color) lipgloss.Style { return lipgloss.NewStyle().Foreground(c) }

// fit cuts a plain line to the terminal width.
func fit(s string, w int) string {
	r := []rune(s)
	if len(r) <= w {
		return s
	}
	if w <= 1 {
		return string(r[:max(w, 0)])
	}
	return string(r[:w-1]) + "…"
}

type fileRow struct{ kind, path string }

var kindStyle = map[string]lipgloss.Style{"A": fg(colGreen), "M": fg(colYellow), "R": fg(colAccent), "D": fg(colRed), "!": fg(colRed).Bold(true)}

// allFileRows lists drift first (it needs a decision), then uploads, then deletions.
func (m model) allFileRows() []fileRow {
	if m.snap == nil || m.snap.Plan == nil {
		return nil
	}
	p := m.snap.Plan
	var rows []fileRow
	for _, d := range p.Files.Drift {
		rows = append(rows, fileRow{"!", d.Path})
	}
	for _, f := range p.Files.Upload {
		rows = append(rows, fileRow{f.Status, f.Path})
	}
	for _, f := range p.Files.Delete {
		rows = append(rows, fileRow{"D", f})
	}
	return rows
}

func (m model) fileRows() []fileRow {
	q := strings.ToLower(m.filter.Value())
	if q == "" {
		return m.allFileRows()
	}
	var rows []fileRow
	for _, r := range m.allFileRows() {
		if strings.Contains(strings.ToLower(r.path), q) {
			rows = append(rows, r)
		}
	}
	return rows
}

type dbRow struct {
	conn, level, sql string
	reasons          []string
}

func (m model) dbRows() []dbRow {
	if m.snap == nil {
		return nil
	}
	var rows []dbRow
	for _, c := range m.snap.DB {
		for _, s := range c.Stmts {
			rows = append(rows, dbRow{c.Conn, s.Level, s.SQL, s.Reasons})
		}
		for _, s := range c.Skipped {
			rows = append(rows, dbRow{c.Conn, "skipped", s, []string{"destrutiva: fora do plano sem --allow-destructive"}})
		}
	}
	return rows
}

func (m model) listLen() int {
	switch m.screen {
	case scrFiles:
		return len(m.fileRows())
	case scrDB:
		return len(m.dbRows())
	case scrReleases:
		if m.snap != nil {
			return len(m.snap.Releases)
		}
	}
	return 0
}

func (m model) View() tea.View {
	v := tea.NewView(m.render())
	v.AltScreen = true
	v.WindowTitle = "madeploy · " + m.env
	return v
}

func (m model) render() string {
	var b strings.Builder
	b.WriteString(m.header() + "\n")
	switch {
	case m.wiz != nil:
		b.WriteString(m.stepper(m.wiz, false, false) + "\n")
	case m.screen == scrExec && m.flow != nil:
		b.WriteString(m.stepper(m.flow, !m.running, !m.running && m.resultErr) + "\n")
	default:
		b.WriteString(m.tabs() + "\n")
	}
	lines := strings.Split(strings.TrimRight(m.body(), "\n"), "\n")
	h := m.bodyHeight()
	if len(lines) > h {
		lines = lines[:h]
	}
	for len(lines) < h {
		lines = append(lines, "")
	}
	b.WriteString(strings.Join(lines, "\n") + "\n\n")
	b.WriteString(m.footer())
	return b.String()
}

// header: "madeploy  production · sisvita-prod:/var/www/html · inplace      ● 3 mudança(s)".
// On a narrow terminal the location is dropped first, then the status.
func (m model) header() string {
	name := m.paint("madeploy", lipgloss.NewStyle().Bold(true)) + "  " + m.paint(m.env, lipgloss.NewStyle().Bold(true).Foreground(colAccent))
	text, st := m.status()
	right := m.paint(text, st)
	room := m.w - lipgloss.Width(name) - lipgloss.Width(right) - 2
	if room < 0 {
		return fit("madeploy  "+m.env, m.w)
	}
	left := name
	if m.snap != nil && room >= 12 {
		left += m.paint(fit(fmt.Sprintf(" · %s · %s:%s", orDash(m.snap.Strategy), m.snap.SSH, m.snap.Path), room), fg(colDim))
	}
	return left + strings.Repeat(" ", m.w-lipgloss.Width(left)-lipgloss.Width(right)) + right
}

// status is the one-glance state of the environment.
func (m model) status() (string, lipgloss.Style) {
	switch {
	case m.running:
		return "▶ executando", fg(colAccent).Bold(true)
	case m.loading && m.snap == nil:
		return "… carregando", fg(colDim)
	case m.err != nil:
		return "✗ erro ao carregar", fg(colRed).Bold(true)
	case m.snap == nil || m.snap.Plan == nil:
		return "", lipgloss.NewStyle()
	case m.snap.Locked:
		return "■ lock ativo", fg(colYellow).Bold(true)
	case len(m.snap.Plan.Files.Drift) > 0:
		return "▲ drift no servidor", fg(colYellow).Bold(true)
	case m.snap.Plan.NoOp():
		return "✓ em dia", fg(colGreen)
	}
	p := m.snap.Plan
	return fmt.Sprintf("● %d mudança(s) para enviar", len(p.Files.Upload)+len(p.Files.Delete)+len(p.Migrations)), fg(colAccent)
}

func (m model) tabs() string {
	var parts []string
	for i, n := range screenNames {
		label := fmt.Sprintf(" %d %s ", i+1, n)
		if i == m.screen {
			label = m.paint(fmt.Sprintf("[%d %s]", i+1, n), lipgloss.NewStyle().Bold(true).Foreground(colAccent))
		}
		parts = append(parts, label)
	}
	if s := strings.Join(parts, ""); lipgloss.Width(s) <= m.w {
		return s
	}
	parts = parts[:0] // narrow terminal: numbers only, name of the active screen
	for i := range screenNames {
		l := fmt.Sprintf(" %d ", i+1)
		if i == m.screen {
			l = m.paint(fmt.Sprintf("[%d %s]", i+1, screenNames[i]), lipgloss.NewStyle().Bold(true))
		}
		parts = append(parts, l)
	}
	return strings.Join(parts, "")
}

func (m model) footer() string {
	dim := func(t string) string { return m.paint(fit(t, m.w), fg(colDim)) }
	switch {
	case m.wiz != nil:
		return dim(m.wizardFooter())
	case m.filtering:
		return "/ " + m.filter.View()
	case m.result != "":
		st := fg(colGreen)
		if m.resultErr {
			st = fg(colRed)
		}
		return m.paint(fit(strings.ReplaceAll(m.result, "\n", " · "), m.w), st)
	case m.running:
		return dim("c cancela entre etapas · ↑↓ rola o log")
	case m.help || m.detail:
		return dim("↑↓ rolar · esc voltar")
	}
	hints := map[int]string{
		scrDash:     "d deploy · tab/1-6 telas · r recarregar · ? ajuda · q sair",
		scrFiles:    "↑↓ mover · enter diff · / filtrar · d deploy · ? ajuda · q sair",
		scrDB:       "↑↓ mover · enter SQL completo · d deploy · ? ajuda · q sair",
		scrPerms:    "d deploy · tab/1-6 telas · ? ajuda · q sair",
		scrExec:     "↑↓ rola o log · 1 painel · 6 releases · ? ajuda · q sair",
		scrReleases: "↑↓ mover · enter rollback para a linha · ? ajuda · q sair",
	}
	return dim(hints[m.screen])
}

func (m model) body() string {
	switch {
	case m.wiz != nil:
		return m.wizardBody()
	case m.help:
		return helpText
	case m.detail:
		return m.paint(fit(m.detailTitle, m.w), lipgloss.NewStyle().Bold(true)) + "\n" + m.vp.View()
	case m.err != nil:
		return m.paint("Não foi possível ler o servidor", fg(colRed).Bold(true)) + "\n\n" + m.err.Error() +
			"\n\nr tenta de novo · q sai. Para diagnosticar: madeploy doctor " + m.env
	case m.snap == nil:
		return "Lendo o servidor e calculando o plano…\n\n" + m.paint("(só leitura; nada é alterado)", fg(colDim))
	}
	switch m.screen {
	case scrDash:
		return m.dashboard()
	case scrFiles:
		return m.filesView()
	case scrDB:
		return m.dbView()
	case scrPerms:
		return m.permsView()
	case scrExec:
		return m.execView()
	}
	return m.releasesView()
}

const helpText = `Telas (tab, ← → ou 1-6)
  1 Painel      situação do ambiente e próximo passo
  2 Arquivos    A novo · M alterado · R renomeado · D removido · ! drift
                enter mostra o diff produção × repositório; / filtra
  3 Banco       instruções do diff de esquema por risco; enter = SQL
  4 Permissões  ajustes que o deploy vai aplicar
  5 Execução    etapas e log ao vivo do deploy/rollback
  6 Releases    deploys anteriores; enter abre o assistente de rollback

Assistentes
  d             deploy: revisar → decidir → confirmar → executar
  enter em 6    rollback: revisar → confirmar → executar
  esc volta um passo; nada muda no servidor antes de digitar o ambiente.

Outras teclas
  ↑↓ j k mover · r recarrega · c cancela entre etapas · q sai

O plano é recalculado sob o lock no deploy; se mudou desde a tela,
o deploy recusa. Qualquer tecla fecha esta ajuda.`

func (m model) dashboard() string {
	s, p := m.snap, m.snap.Plan
	var b strings.Builder
	row := func(k, v string) { b.WriteString(fit(fmt.Sprintf("  %-12s %s", k, v), m.w) + "\n") }
	b.WriteString(m.paint("Situação", lipgloss.NewStyle().Bold(true)) + "\n")
	row("no ar", short(s.State.Commit)+"  "+when(s.State.DeployedAt)+" por "+orDash(s.State.Operator))
	if s.State.Release != "" {
		row("release", s.State.Release)
	}
	if p == nil {
		return b.String()
	}
	row("local", short(p.Commit)+"  branch "+p.Branch)
	b.WriteString("\n" + m.paint("Pendências", lipgloss.NewStyle().Bold(true)) + "\n")
	row("arquivos", fmt.Sprintf("%d a enviar · %d a remover", len(p.Files.Upload), len(p.Files.Delete)))
	if n := len(p.Files.Drift); n > 0 {
		row("drift", m.paint(fmt.Sprintf("%d alterado(s) à mão no servidor: decida no assistente de deploy", n), fg(colYellow)))
	} else {
		row("drift", "nenhum")
	}
	row("migrações", fmt.Sprintf("%d pendente(s)", len(p.Migrations)))
	row("permissões", fmt.Sprintf("%d ajuste(s)", len(p.Permissions)))
	destructive := 0
	for _, r := range m.dbRows() {
		if r.level == "destructive" || r.level == "skipped" {
			destructive++
		}
	}
	if destructive > 0 {
		row("esquema", m.paint(fmt.Sprintf("%d instrução(ões) destrutiva(s) no diff (tela 3)", destructive), fg(colRed)))
	}
	if s.Locked {
		row("lock", m.paint("ATIVO: deploy em andamento ou interrompido", fg(colYellow)))
	}
	for _, w := range p.Warnings {
		b.WriteString(m.paint(fit("  ! "+w, m.w), fg(colYellow)) + "\n")
	}
	b.WriteString("\n" + m.paint("Próximo passo", lipgloss.NewStyle().Bold(true)) + "\n")
	next := "d abre o assistente de deploy: revisar → decidir → confirmar → executar"
	switch {
	case s.Locked:
		next = "aguarde o deploy em andamento; se nenhum estiver rodando: madeploy unlock " + m.env
	case p.NoOp():
		next = "nada a fazer: o servidor já está no commit local"
	}
	b.WriteString(fit("  "+next, m.w) + "\n")
	return b.String()
}

// window returns the visible rows [from, to) keeping the cursor on screen.
func (m model) window(n, cursor int) (int, int) {
	h := m.bodyHeight() - 1
	from := 0
	if cursor >= h {
		from = cursor - h + 1
	}
	return from, min(n, from+h)
}

func (m model) filesView() string {
	rows := m.fileRows()
	var b strings.Builder
	title := fmt.Sprintf("%d item(ns) · A novo · M alterado · R renomeado · D removido · ! drift", len(rows))
	if m.filter.Value() != "" {
		title = fmt.Sprintf("%d de %d · filtro: %s", len(rows), len(m.allFileRows()), m.filter.Value())
	}
	b.WriteString(m.paint(fit(title, m.w), fg(colDim)) + "\n")
	if len(rows) == 0 {
		if m.filter.Value() != "" {
			return b.String() + "nenhum arquivo com esse nome · / altera o filtro"
		}
		return b.String() + "nada a enviar: os arquivos do servidor são iguais aos do repositório"
	}
	cur := min(m.cursor[scrFiles], len(rows)-1)
	from, to := m.window(len(rows), cur)
	for i := from; i < to; i++ {
		r := rows[i]
		b.WriteString(m.paint(fit(fmt.Sprintf("%s %s %s", pointer(i == cur), r.kind, r.path), m.w), kindStyle[r.kind]) + "\n")
	}
	return b.String()
}

func (m model) dbView() string {
	var b strings.Builder
	for _, c := range m.snap.DB {
		if c.Err != "" {
			b.WriteString(m.paint(fit(c.Conn+": "+c.Err, m.w), fg(colRed)) + "\n")
		}
	}
	if m.snap.Plan != nil && len(m.snap.Plan.Migrations) > 0 {
		b.WriteString(fit("migrações pendentes: "+strings.Join(m.snap.Plan.Migrations, ", "), m.w) + "\n")
	}
	rows := m.dbRows()
	if len(rows) == 0 {
		return b.String() + "esquema do repositório = produção: nenhuma instrução"
	}
	cur := min(m.cursor[scrDB], len(rows)-1)
	tags := map[string]string{"safe": "seguro    ", "warning": "atenção   ", "destructive": "DESTRUTIVO", "skipped": "fora      "}
	styles := map[string]lipgloss.Style{"safe": fg(colGreen), "warning": fg(colYellow), "destructive": fg(colRed).Bold(true), "skipped": fg(colRed)}
	from, to := m.window(len(rows), cur)
	for i := from; i < to; i++ {
		r := rows[i]
		line := fit(fmt.Sprintf("%s %s %-10s %s", pointer(i == cur), tags[r.level], r.conn, oneLine(r.sql)), m.w)
		b.WriteString(m.paint(line, styles[r.level]) + "\n")
	}
	return b.String()
}

func (m model) permsView() string {
	if m.snap.Plan == nil || len(m.snap.Plan.Permissions) == 0 {
		return "nenhum ajuste de permissão neste deploy"
	}
	var b strings.Builder
	for _, op := range m.snap.Plan.Permissions {
		b.WriteString(fit("· "+op.Desc, m.w) + "\n")
	}
	return b.String()
}

func (m model) execView() string {
	if len(m.steps) == 0 && !m.running {
		return "Nenhuma execução nesta sessão.\n\n  d          assistente de deploy\n  6 + enter  assistente de rollback"
	}
	done := 0
	for _, s := range m.steps {
		if s.status == "ok" {
			done++
		}
	}
	barW := max(min(m.w-20, 40), 10)
	filled := 0
	if len(m.steps) > 0 {
		filled = barW * done / len(m.steps)
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("[%s%s] %d/%d etapas\n", strings.Repeat("#", filled), strings.Repeat("-", barW-filled), done, len(m.steps)))
	marks := map[string]string{"wait": "·", "run": ">", "ok": "✓", "fail": "✗"}
	styles := map[string]lipgloss.Style{"wait": fg(colDim), "run": fg(colAccent), "ok": fg(colGreen), "fail": fg(colRed)}
	for _, s := range m.steps {
		b.WriteString(m.paint(fit(fmt.Sprintf("%s %-13s %s", marks[s.status], s.name, s.duration), m.w), styles[s.status]) + "\n")
	}
	b.WriteString(m.paint(strings.Repeat("─", m.w), fg(colDim)) + "\n")
	b.WriteString(m.logvp.View())
	return b.String()
}

func (m model) releasesView() string {
	rels := m.snap.Releases
	if len(rels) == 0 {
		return "Nenhum deploy com backup ainda: o primeiro deploy aparece aqui."
	}
	var b strings.Builder
	b.WriteString(m.paint(fit(fmt.Sprintf("   %-20s %-10s %-10s %s", "ID", "ANTES", "DEPOIS", "OPERADOR"), m.w), fg(colDim)) + "\n")
	cur := min(m.cursor[scrReleases], len(rels)-1)
	from, to := m.window(len(rels), cur)
	for i := from; i < to; i++ {
		r := rels[i]
		mark := " "
		if r.Current {
			mark = "*"
		}
		line := fit(fmt.Sprintf("%s%s %-20s %-10s %-10s %s", pointer(i == cur), mark, r.ID, short(r.CommitBefore), short(r.CommitAfter), r.Operator), m.w)
		if r.Current {
			line = m.paint(line, fg(colGreen))
		}
		b.WriteString(line + "\n")
	}
	b.WriteString("\n" + m.paint(fit("* = versão no ar · enter abre o assistente de rollback (o banco não é alterado)", m.w), fg(colDim)))
	return b.String()
}

func pointer(on bool) string {
	if on {
		return "›"
	}
	return " "
}

func oneLine(s string) string { return strings.Join(strings.Fields(s), " ") }

func short(c string) string {
	if len(c) > 10 {
		return c[:10]
	}
	return orDash(c)
}

func orDash(s string) string {
	if s == "" {
		return "—"
	}
	return s
}

func when(t time.Time) string {
	if t.IsZero() {
		return "nunca"
	}
	return t.Local().Format("02/01 15:04")
}
