package cli

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"strings"
	"sync"
)

// Named credential profiles (#879, layer 2; TASK-5255): several saved logins
// per server, one chosen per command. The choice, first match wins:
//
//  1. --profile on this command, `--profile default` included
//  2. PAD_TOKEN, where it may be sent (EnvTokenFor)
//  3. PAD_PROFILE
//  4. DefaultProfile
//
// --profile beats PAD_TOKEN because a flag typed on this command must not be
// overridden by ambient environment and act as someone else. There is no
// stored current profile, and .pad.toml cannot choose one: anyone can commit
// a .pad.toml.
//
// A chosen profile with nothing saved for the server has no credentials. It
// never falls back to the default login or any other.

// DefaultProfile is the profile in use when none is chosen. It is the login
// every pad before named profiles saved and still reads.
const DefaultProfile = "default"

// ErrInvalidProfile is wrapped by every refusal of an unusable profile name.
// Its text contains "invalid", which the stdio MCP transport classifies as a
// validation failure.
var ErrInvalidProfile = errors.New("invalid profile name")

var profileNameRE = regexp.MustCompile(`\A[A-Za-z0-9][A-Za-z0-9._-]{0,63}\z`)

// The --profile flag as given on this command. set is tracked apart from the
// value: `--profile "$UNSET"` is a mistake to refuse, not no choice.
var (
	profileFlagMu   sync.Mutex
	profileFlagName string
	profileFlagSet  bool
)

// SetProfileFlag records --profile. The name is not checked here, so that a
// command which must stay silent (`pad session activity`) can; ActiveProfile
// reports an invalid one.
func SetProfileFlag(name string) {
	profileFlagMu.Lock()
	defer profileFlagMu.Unlock()
	profileFlagName, profileFlagSet = name, true
}

// ClearProfileFlag forgets --profile, as if it was not given.
func ClearProfileFlag() {
	profileFlagMu.Lock()
	defer profileFlagMu.Unlock()
	profileFlagName, profileFlagSet = "", false
}

// ProfileFlag returns --profile as given, and whether it was given. A process
// pad starts to act as the same user is passed exactly this; PAD_PROFILE
// reaches it through the environment.
func ProfileFlag() (name string, set bool) {
	profileFlagMu.Lock()
	defer profileFlagMu.Unlock()
	return profileFlagName, profileFlagSet
}

// ValidateProfileName returns an error wrapping ErrInvalidProfile unless name
// can name a profile. Valid names need no shell quoting.
func ValidateProfileName(name string) error {
	if profileNameRE.MatchString(name) {
		return nil
	}
	return fmt.Errorf("%w %q: use 1 to 64 letters, digits, '.', '_' or '-', starting with a letter or digit", ErrInvalidProfile, name)
}

// envProfile is PAD_PROFILE trimmed; "" means unset.
func envProfile() string {
	return strings.TrimSpace(os.Getenv("PAD_PROFILE"))
}

// ActiveProfile returns the profile this command reads and saves, from
// --profile, PAD_PROFILE or DefaultProfile. Whether PAD_TOKEN is used instead
// is EnvTokenFor's decision. An unusable name is an error, never the default.
func ActiveProfile() (string, error) {
	if name, set := ProfileFlag(); set {
		if err := ValidateProfileName(name); err != nil {
			return "", fmt.Errorf("--profile: %w", err)
		}
		return name, nil
	}
	if name := envProfile(); name != "" {
		if err := ValidateProfileName(name); err != nil {
			return "", fmt.Errorf("PAD_PROFILE: %w", err)
		}
		return name, nil
	}
	return DefaultProfile, nil
}

// AuthCommand returns the `pad auth <args>` command to print, with --profile
// when a bare one would act on another profile than this command does.
func AuthCommand(args string) string {
	command := "pad auth " + args
	name, err := ActiveProfile()
	if err != nil {
		return command
	}
	if env := envProfile(); name == DefaultProfile && (env == "" || env == DefaultProfile) {
		return command
	}
	return command + " --profile " + name
}

// LoginCommand is the sign-in command to print for the active profile.
func LoginCommand() string {
	return AuthCommand("login")
}
