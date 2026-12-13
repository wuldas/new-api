package system_setting

import "regexp"

// UpdateCheckRepo is the GitHub repository the console checks for releases, in
// owner/repo form. An empty value falls back to the default on the console side.
var UpdateCheckRepo = "QuantumNous/new-api"

var updateCheckRepoPattern = regexp.MustCompile(`^[A-Za-z0-9._-]+/[A-Za-z0-9._-]+$`)

func IsValidUpdateCheckRepo(value string) bool {
	return value == "" || updateCheckRepoPattern.MatchString(value)
}
