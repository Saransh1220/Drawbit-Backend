package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"math"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
)

const (
	unitCoverageFloor        = 40.0
	integrationCoverageFloor = 58.0
)

func main() {
	integration := flag.Bool("integration", false, "include PostgreSQL integration tests")
	threshold := flag.Float64("threshold", unitCoverageFloor, "minimum statement coverage percentage (58 for integration by default)")
	flag.Parse()
	explicitThreshold := false
	flag.Visit(func(f *flag.Flag) { explicitThreshold = explicitThreshold || f.Name == "threshold" })
	if *integration && !explicitThreshold {
		*threshold = integrationCoverageFloor
	}
	if err := report(*integration, *threshold); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func report(integration bool, threshold float64) error {
	if math.IsNaN(threshold) || threshold < 0 || threshold > 100 {
		return fmt.Errorf("threshold must be between 0 and 100")
	}
	suite := "unit"
	if integration {
		suite = "integration"
		if strings.TrimSpace(os.Getenv("DRAWBIT_TEST_DATABASE_URL")) == "" {
			return fmt.Errorf("set DRAWBIT_TEST_DATABASE_URL to a migrated test database")
		}
	}
	dir := filepath.Join("coverage", suite)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	for _, name := range []string{"coverage.out", "functions.txt", "index.html", "summary.json", "test-report.jsonl"} {
		if err := os.Remove(filepath.Join(dir, name)); err != nil && !os.IsNotExist(err) {
			return err
		}
	}

	profile := filepath.Join(dir, "coverage.out")
	testReport := filepath.Join(dir, "test-report.jsonl")
	log, err := os.Create(testReport)
	if err != nil {
		return err
	}
	test := goCommand("test", "-json", "-count=1", "-short="+strconv.FormatBool(!integration),
		"-covermode=atomic", "-coverpkg=./cmd/...,./internal/...,./pkg/...", "-coverprofile="+profile, "./...")
	test.Stdout, test.Stderr = log, os.Stderr
	testErr := test.Run()
	if err := log.Close(); err != nil {
		return err
	}
	if _, err := os.Stat(profile); err != nil {
		return fmt.Errorf("coverage profile unavailable, see %s: %w", testReport, err)
	}

	functions := goCommand("tool", "cover", "-func", profile)
	functions.Stderr = os.Stderr
	breakdown, err := functions.Output()
	if err != nil {
		return fmt.Errorf("read coverage profile (see %s): %w", testReport, err)
	}
	if err := os.WriteFile(filepath.Join(dir, "functions.txt"), breakdown, 0o644); err != nil {
		return err
	}
	htmlPath := filepath.Join(dir, "index.html")
	html := goCommand("tool", "cover", "-html", profile, "-o", htmlPath)
	html.Stderr = os.Stderr
	if err := html.Run(); err != nil {
		return fmt.Errorf("render HTML coverage: %w", err)
	}

	var percent float64
	text := strings.TrimSpace(string(breakdown))
	totalLine := text[strings.LastIndex(text, "\n")+1:]
	if _, err := fmt.Sscanf(totalLine, "total: (statements) %f%%", &percent); err != nil {
		return fmt.Errorf("coverage profile did not report a statement total: %w", err)
	}
	summary, err := json.MarshalIndent(struct {
		Suite             string  `json:"suite"`
		StatementCoverage float64 `json:"statementCoverage"`
		Threshold         float64 `json:"threshold"`
		TestsPassed       bool    `json:"testsPassed"`
	}{suite, percent, threshold, testErr == nil}, "", "  ")
	if err != nil {
		return err
	}
	if err := os.WriteFile(filepath.Join(dir, "summary.json"), summary, 0o644); err != nil {
		return err
	}
	fmt.Printf("%s coverage: %.1f%% statements (minimum %.1f%%)\nHTML report: %s\n", suite, percent, threshold, htmlPath)
	if testErr != nil {
		return fmt.Errorf("tests failed (see %s): %w", testReport, testErr)
	}
	if percent < threshold {
		return fmt.Errorf("statement coverage is below the threshold")
	}
	return nil
}

func goCommand(args ...string) *exec.Cmd {
	// Coverage subprocesses must use the same Go toolchain as this runner.
	bin := filepath.Join(runtime.GOROOT(), "bin")
	name := "go"
	if runtime.GOOS == "windows" {
		name = "go.exe"
	}
	command := exec.Command(filepath.Join(bin, name), args...)
	command.Env = append(os.Environ(), "PATH="+bin+string(os.PathListSeparator)+os.Getenv("PATH"))
	return command
}
