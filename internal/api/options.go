package api

import (
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/DesiPwr/agenticforeman/internal/testcmd"
	"github.com/DesiPwr/agenticforeman/internal/toolallow"
)

// Validate refuses options a run cannot start with, naming the option by
// its afm start flag. The server checks before the backend records a run,
// so a bad option leaves no stopped run behind. Each error wraps ErrInvalid.
func (o RunOptions) Validate() error {
	// A run of named tickets takes its tracker project from them, or runs
	// without one when they are under different projects.
	if len(o.Tickets) == 0 && strings.TrimSpace(o.Project) == "" {
		return invalid("--project is required")
	}
	required := []struct{ flag, value string }{
		{"--team", o.Team}, {"--github-repo", o.GitHubRepo}, {"--repo", o.Repo},
		{"--ready-state", o.ReadyState}, {"--in-progress-state", o.InProgressState},
		{"--review-state", o.ReviewState}, {"--done-state", o.DoneState},
		{"--remote", o.Remote},
	}
	for _, r := range required {
		if strings.TrimSpace(r.value) == "" {
			return invalid("%s is required", r.flag)
		}
	}
	switch {
	case o.Builders < 0:
		return invalid("--builders must not be negative, not %d", o.Builders)
	case o.QA < 0:
		return invalid("--qa must not be negative, not %d", o.QA)
	case o.Reviewers < 0:
		return invalid("--reviewers must not be negative, not %d", o.Reviewers)
	case o.MaxAgents < 0:
		return invalid("--max-agents must not be negative, not %d", o.MaxAgents)
	case o.Poll <= 0:
		return invalid("--poll must be more than zero, not %s", o.Poll)
	case o.TimeCap <= 0:
		return invalid("--time-cap must be more than zero, not %s", o.TimeCap)
	case o.CheckTimeout <= 0:
		return invalid("--check-timeout must be more than zero, not %s", o.CheckTimeout)
	case len(o.Checks)+len(o.StackChecks) == 0:
		return invalid("--check is required: the review gate needs at least one check; give it with --check on afm plan, afm start or afm run, " +
			"keep it on the project with afm project set <name> check=<command>, or add a [stacks.<name>] recipe with checks to the pack")
	case slices.ContainsFunc(o.Checks, func(c string) bool { return strings.TrimSpace(c) == "" }):
		return invalid("--check must not be blank")
	case o.TestCommand != "" && testCommandErr(o.TestCommand) != nil:
		return invalid("--test-command: %v", testCommandErr(o.TestCommand))
	case o.UsageMax <= 0 || o.UsageMax > 1:
		return invalid("--usage-max must be above 0 and at most 1, not %v", o.UsageMax)
	case o.ReviewRounds < 0:
		return invalid("--review-rounds must not be negative, not %d", o.ReviewRounds)
	case o.LeaseIdle < 0:
		return invalid("--lease-idle must not be negative, not %s", o.LeaseIdle)
	case o.StalledKeep < 0:
		return invalid("--stalled-keep must not be negative, not %s", o.StalledKeep)
	case o.SetupService != "" && len(o.Compose) == 0:
		return invalid("--setup-service needs a stack: give its --compose files")
	case o.Setup != "" && o.SetupService == "":
		return invalid("--setup needs a --setup-service to run in")
	}
	if err := checkOtherRepos(o.GitHubRepo, o.OtherRepos); err != nil {
		return invalid("--with-repo: %v", err)
	}
	if err := o.validateTestCommands(); err != nil {
		return err
	}
	if err := o.validateInStack(); err != nil {
		return err
	}
	if err := CheckBuilderAllow(o.BuilderAllow); err != nil {
		return invalid("--builder-allow %v", err)
	}
	return o.validateCapacity()
}

// CheckBuilderAllow refuses the first pattern a run may not add to the
// builder's tools, saying why.
func CheckBuilderAllow(patterns []string) error {
	for _, p := range patterns {
		if err := toolallow.Check(p); err != nil {
			return err //nolint:wrapcheck // the caller names the option
		}
	}
	return nil
}

// validateInStack refuses in-stack options with no runner to run them in,
// and a runner with no stack.
func (o RunOptions) validateInStack() error {
	noImage := strings.TrimSpace(o.StackImage) == ""
	switch {
	case !noImage && len(o.Compose) == 0:
		return invalid("--stack-image needs a stack: give its --compose files")
	case len(o.StackChecks) > 0 && noImage:
		return invalid("--stack-check needs a --stack-image to run in")
	case slices.ContainsFunc(o.StackChecks, func(c string) bool { return strings.TrimSpace(c) == "" }):
		return invalid("--stack-check must not be blank")
	case o.StackTestCommand != "" && noImage:
		return invalid("--stack-test-command needs a --stack-image to run in")
	case o.StackTestCommand != "" && testCommandErr(o.StackTestCommand) != nil:
		return invalid("--stack-test-command: %v", testCommandErr(o.StackTestCommand))
	case o.StackEgress && noImage:
		return invalid("--stack-egress needs a --stack-image")
	}
	return nil
}

// validateCapacity refuses capacity limits that cannot hold. Zero is
// allowed everywhere: it takes the default.
func (o RunOptions) validateCapacity() error {
	switch {
	case o.MaxSandbox < 0:
		return invalid("--max-sandbox must not be negative, not %d", o.MaxSandbox)
	case o.MemoryFloorMB < 0:
		return invalid("--memory-floor-mb must not be negative, not %d", o.MemoryFloorMB)
	case o.SandboxMemoryMB < 0:
		return invalid("--sandbox-memory-mb must not be negative, not %d", o.SandboxMemoryMB)
	case o.LoadCap < 0:
		return invalid("--load-cap must not be negative, not %v", o.LoadCap)
	case o.CPUIdleFloor < 0 || o.CPUIdleFloor > 100:
		return invalid("--cpu-idle-floor must be from 0 to 100, not %v", o.CPUIdleFloor)
	case o.WeeklyCap < 0 || o.WeeklyCap > 1:
		return invalid("--weekly-cap must be from 0 to 1, not %v", o.WeeklyCap)
	}
	return nil
}

// validateTestCommands refuses a named one-test command no run_check could
// fill, or a negative repeat cap.
func (o RunOptions) validateTestCommands() error {
	for _, name := range slices.Sorted(maps.Keys(o.TestCommands)) {
		if !testCommandName.MatchString(name) {
			return invalid("test_commands: %q is not a name: use letters, digits, - and _", name)
		}
		if err := testCommandErr(o.TestCommands[name]); err != nil {
			return invalid("test_commands %s: %v", name, err)
		}
	}
	if o.CheckRepeatMax < 0 {
		return invalid("check_repeat_max must not be negative, not %d", o.CheckRepeatMax)
	}
	return nil
}

func testCommandErr(s string) error {
	_, err := testcmd.Parse(s)
	return err //nolint:wrapcheck // the caller names the flag
}

func invalid(format string, args ...any) error {
	return fmt.Errorf("run option %s: %w", fmt.Sprintf(format, args...), ErrInvalid)
}
