package tui

import (
	"context"
	"fmt"
	"os"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// EnvChoice is one environment offered by PickEnv.
type EnvChoice struct{ Name, SSH, Path, Strategy, Branch string }

type picker struct {
	choices []EnvChoice
	cursor  int
	chosen  string
	w       int
	noColor bool
}

// PickEnv asks which environment to open; "" means the operator quit.
// A single environment is returned without asking.
func PickEnv(ctx context.Context, choices []EnvChoice) (string, error) {
	if len(choices) == 1 {
		return choices[0].Name, nil
	}
	p := picker{choices: choices, w: 80, noColor: os.Getenv("NO_COLOR") != ""}
	out, err := tea.NewProgram(p, tea.WithContext(ctx)).Run()
	if err != nil {
		return "", err
	}
	return out.(picker).chosen, nil
}

func (p picker) Init() tea.Cmd { return nil }

func (p picker) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		p.w = msg.Width
	case tea.KeyPressMsg:
		switch key := msg.String(); key {
		case "q", "esc", "ctrl+c":
			return p, tea.Quit
		case "up", "k":
			p.cursor = max(p.cursor-1, 0)
		case "down", "j", "tab":
			p.cursor = min(p.cursor+1, len(p.choices)-1)
		case "enter":
			p.chosen = p.choices[p.cursor].Name
			return p, tea.Quit
		default:
			if len(key) == 1 && key[0] >= '1' && int(key[0]-'1') < len(p.choices) {
				p.chosen = p.choices[key[0]-'1'].Name
				return p, tea.Quit
			}
		}
	}
	return p, nil
}

func (p picker) paint(s string, st lipgloss.Style) string {
	if p.noColor {
		return s
	}
	return st.Render(s)
}

func (p picker) render() string {
	var b strings.Builder
	b.WriteString(p.paint("madeploy", lipgloss.NewStyle().Bold(true)) + "\n\n")
	b.WriteString(p.paint("Em qual ambiente você quer trabalhar?", lipgloss.NewStyle().Bold(true)) + "\n\n")
	nameW := 0
	for _, c := range p.choices {
		nameW = max(nameW, len([]rune(c.Name)))
	}
	for i, c := range p.choices {
		st := lipgloss.NewStyle()
		if i == p.cursor {
			st = st.Bold(true).Foreground(colAccent)
		}
		line := fmt.Sprintf("%s %d  %-*s  %s", pointer(i == p.cursor), i+1, nameW, c.Name, orDash(c.Strategy))
		b.WriteString(p.paint(fit(line, p.w), st) + "\n")
		where := fmt.Sprintf("      %s:%s", c.SSH, c.Path)
		if c.Branch != "" {
			where += " · branch " + c.Branch
		}
		b.WriteString(p.paint(fit(where, p.w), fg(colDim)) + "\n")
	}
	b.WriteString("\n" + p.paint(fit("↑↓ escolher · enter ou 1-9 abrir · q sair · nada é lido do servidor antes de escolher", p.w), fg(colDim)))
	return b.String()
}

func (p picker) View() tea.View {
	v := tea.NewView(p.render())
	v.AltScreen = true
	v.WindowTitle = "madeploy · escolha o ambiente"
	return v
}
