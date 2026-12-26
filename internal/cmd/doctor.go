package cmd

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/thevibeworks/ccx/internal/config"
	"github.com/thevibeworks/ccx/internal/provider"
)

var doctorCmd = &cobra.Command{
	Use:   "doctor",
	Short: "Check what ccx can read and what is missing",
	Long: `Check which agents left sessions here, and what ccx cannot show of them.

Also checks that the record is whole: Claude Code's transcript
retention (cleanupPeriodDays; the default deletes after 30 days), and
whether every session named in prompt history still has a transcript
on disk. A month that fell out of the store is listed with its prompt
and session counts.

And that its costs are honest: ccx carries the vendors' list prices, a
model that came out later has none, and doctor names it with its share
of the tokens.`,
	RunE: runDoctor,
}

func runDoctor(cmd *cobra.Command, args []string) error {
	projects, err := provider.Default().DiscoverProjects()
	if err != nil {
		return fmt.Errorf("the sessions could not be read: %w", err)
	}
	sessions, folders := map[string]int{}, map[string]int{}
	for _, p := range projects {
		seen := map[string]bool{}
		for _, s := range p.Sessions {
			sessions[s.Provider]++
			if !seen[s.Provider] {
				seen[s.Provider] = true
				folders[s.Provider]++
			}
		}
	}

	var trouble []string
	claudeHome, codexHome := config.ClaudeHome(), config.CodexHome()
	total := 0
	for _, agent := range []struct{ name, id, home string }{
		{"Claude Code", "claude-code", claudeHome},
		{"Codex", "codex", codexHome},
		{"Grok", "grok", config.GrokHome()},
	} {
		n := sessions[agent.id]
		total += n
		state := plural(n, "session") + " in " + plural(folders[agent.id], "project")
		if _, err := os.Stat(agent.home); err != nil {
			state = "not on this machine" // most people have one agent, not three
		} else if n == 0 {
			state = "no sessions"
		}
		say(agent.name, tilde(agent.home), state)
	}
	if total == 0 {
		trouble = append(trouble, "No sessions found. Kept somewhere else? --claude-home, --codex-home and --grok-home take a folder.")
	}

	if f := viper.ConfigFileUsed(); f != "" {
		say("Config", tilde(f), "")
	} else {
		say("Config", "defaults", "`ccx config init` writes a file to change them")
	}
	if total > 0 {
		priced, unpriced := reportPrices(projects)
		say("Prices", strings.TrimPrefix(priced, "Prices: "), "")
		trouble = append(trouble, unpriced...)
	}
	if _, err := os.Stat(claudeHome); err == nil {
		settings := tilde(filepath.Join(claudeHome, "settings.json"))
		switch days, set, err := claudeRetention(claudeHome); {
		case err != nil:
			trouble = append(trouble, fmt.Sprintf("How long Claude Code keeps sessions is unknown, %s could not be read: %v", settings, err))
		case !set:
			trouble = append(trouble, fmt.Sprintf("Claude Code deletes sessions after %d days. To keep them longer, set \"cleanupPeriodDays\" in %s", days, settings))
		case days == 0:
			trouble = append(trouble, fmt.Sprintf("Claude Code saves no sessions at all: \"cleanupPeriodDays\" is 0 in %s", settings))
		default:
			say("Kept for", plural(days, "day"), "cleanupPeriodDays in "+settings)
		}
	}
	// Does the store still hold what prompt history says happened?
	if prompts, _ := readPromptHistory(promptHistoryFiles(claudeHome, codexHome), "", time.Local); len(prompts) > 0 {
		trouble = append(trouble, reportCoverage(transcriptCoverage(prompts, transcriptIDs(claudeHome, codexHome), time.Local))...)
	}

	if len(trouble) == 0 {
		fmt.Println("\nNothing to fix.")
		return nil
	}
	fmt.Println()
	for _, text := range trouble {
		fmt.Printf("! %s\n", text)
	}
	return nil
}

// say prints one line of the report: what, where, how it is.
func say(what, where, state string) {
	fmt.Println(strings.TrimRight(fmt.Sprintf("%-12s %-28s %s", what, where, state), " "))
}
