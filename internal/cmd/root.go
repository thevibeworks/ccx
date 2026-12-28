package cmd

import (
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"

	"github.com/thevibeworks/ccx/internal/config"
	"github.com/thevibeworks/ccx/internal/parser"
)

var (
	cfgFile    string
	claudeHome string
	codexHome  string
	grokHome   string
	version    string
	buildTime  string
)

var rootCmd = &cobra.Command{
	Use:   "ccx",
	Short: "Read the sessions your coding agents leave on this machine",
	Long: `ccx reads the sessions your coding agents leave on this machine: Claude
Code, Codex and Grok. It never changes them.

SESSION is a row of the list (1), the start of an id, or a pasted link.
Without one, a command takes the latest session of this folder.`,
	RunE:          runFront,
	SilenceUsage:  true,
	SilenceErrors: true,
}

// helpGroups is the order of the commands in the help: by what a person
// wants to do, most used first.
var helpGroups = []struct {
	title string
	names string
}{
	{"Read a session", "trace view web export related fork"},
	{"Find and compare", "sessions search projects log insight me"},
	{"Set up", "doctor config skills run completion"},
}

func arrangeHelp() {
	cobra.EnableCommandSorting = false
	byName := map[string]*cobra.Command{}
	for _, c := range rootCmd.Commands() {
		byName[c.Name()] = c
	}
	for _, group := range helpGroups {
		if !rootCmd.ContainsGroup(group.title) {
			rootCmd.AddGroup(&cobra.Group{ID: group.title, Title: group.title + ":"})
		}
		for _, name := range strings.Fields(group.names) {
			if c := byName[name]; c != nil {
				c.GroupID = group.title
				rootCmd.RemoveCommand(c)
				rootCmd.AddCommand(c)
			}
		}
	}
}

func SetVersionInfo(v, bt string) {
	arrangeHelp()
	version = v
	buildTime = bt
	rootCmd.Version = fmt.Sprintf("%s (built %s)", version, buildTime)
}

func Execute() error {
	if stderrIsTerminal() {
		stop := make(chan struct{})
		defer close(stop)
		go sayIndexing(os.Stderr, parser.ScanProgress, 100*time.Millisecond, time.Second, stop)
	}
	return rootCmd.Execute()
}

func stderrIsTerminal() bool {
	info, err := os.Stderr.Stat()
	return err == nil && info.Mode()&os.ModeCharDevice != 0
}

// sayIndexing says, once, that a cold scan is going on when it has taken
// longer than patience: the first run in a fresh cache reads every
// transcript and used to be silent for as long as that takes.
func sayIndexing(out io.Writer, progress func() (done, total int), every, patience time.Duration, stop <-chan struct{}) {
	tick := time.NewTicker(every)
	defer tick.Stop()
	var since time.Time
	for {
		select {
		case <-stop:
			return
		case now := <-tick.C:
			_, total := progress()
			switch {
			case total == 0:
				since = time.Time{}
			case since.IsZero():
				since = now
			case now.Sub(since) >= patience:
				fmt.Fprintf(out, "indexing %d session files (once; the next run is fast)\n", total)
				return
			}
		}
	}
}

func init() {
	cobra.OnInitialize(initConfig)

	rootCmd.PersistentFlags().StringVar(&cfgFile, "config", "", "config file (default: $XDG_CONFIG_HOME/ccx/config.yaml)")
	rootCmd.PersistentFlags().StringVar(&claudeHome, "claude-home", "", "override CLAUDE_CODE_HOME")
	rootCmd.PersistentFlags().StringVar(&codexHome, "codex-home", "", "override CODEX_HOME")
	rootCmd.PersistentFlags().StringVar(&grokHome, "grok-home", "", "override GROK_HOME")

	_ = viper.BindPFlag("claude_code_home", rootCmd.PersistentFlags().Lookup("claude-home"))
	_ = viper.BindPFlag("codex_home", rootCmd.PersistentFlags().Lookup("codex-home"))
	_ = viper.BindPFlag("grok_home", rootCmd.PersistentFlags().Lookup("grok-home"))

	rootCmd.AddCommand(projectsCmd)
	rootCmd.AddCommand(sessionsCmd)
	rootCmd.AddCommand(viewCmd)
	rootCmd.AddCommand(exportCmd)
	rootCmd.AddCommand(configCmd)
	rootCmd.AddCommand(doctorCmd)
	rootCmd.AddCommand(traceCmd)
	rootCmd.AddCommand(logCmd)
	rootCmd.AddCommand(insightCmd)
	rootCmd.AddCommand(skillsCmd)
}

func initConfig() {
	if cfgFile != "" {
		viper.SetConfigFile(cfgFile)
	} else if env := os.Getenv("CCX_CONFIG"); env != "" {
		viper.SetConfigFile(env)
	} else {
		configDir := os.Getenv("XDG_CONFIG_HOME")
		if configDir == "" {
			home, err := os.UserHomeDir()
			if err != nil {
				return
			}
			configDir = home + "/.config"
		}

		ccxConfigDir := configDir + "/ccx"
		viper.AddConfigPath(ccxConfigDir)
		viper.AddConfigPath(".")
		viper.SetConfigName("config")
		viper.SetConfigType("yaml")
	}

	viper.SetEnvPrefix("CCX")
	viper.AutomaticEnv()

	viper.SetDefault("claude_code_home", config.DefaultClaudeHome())
	viper.SetDefault("codex_home", config.DefaultCodexHome())
	viper.SetDefault("grok_home", config.DefaultGrokHome())
	viper.SetDefault("theme", "system")
	viper.SetDefault("locale", "auto")
	viper.SetDefault("rendering.syntax_highlight", true)
	viper.SetDefault("rendering.show_thinking", "collapsed")
	viper.SetDefault("rendering.code_theme", "monokai")
	viper.SetDefault("export.default_format", "html")

	_ = viper.ReadInConfig()

	// Persistent discovery-metadata cache: without it every project or
	// session listing re-scans the full corpus of session files. Loaded
	// lazily on first discovery; safe to point at a missing file.
	parser.SetPriceCatalog(config.PriceCatalogPath(), config.ClaudeStatePaths()...)
	parser.InitMetaCache(filepath.Join(config.DataDir(), "meta-cache.gob"))
}
