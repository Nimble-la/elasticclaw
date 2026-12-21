package install

import "strings"

// ReleaseRepo is the GitHub "owner/name" repository that publishes elasticclaw
// releases. Install, upgrade and claw-bridge downloads all resolve against it.
// Forks that publish their own releases override it at build time:
//
//	go build -ldflags "-X github.com/elasticclaw/elasticclaw/pkg/install.ReleaseRepo=owner/name"
var ReleaseRepo = "elasticclaw/elasticclaw"

// ReleaseOwnerRepo splits ReleaseRepo into owner and repository name.
func ReleaseOwnerRepo() (owner, repo string) {
	owner, repo, _ = strings.Cut(ReleaseRepo, "/")
	return owner, repo
}

// ReleasesURL returns the human-facing releases page of ReleaseRepo.
func ReleasesURL() string {
	return "https://github.com/" + ReleaseRepo + "/releases"
}

// ReleaseDownloadBase returns the base URL for release assets of ReleaseRepo:
// <base>/<tag>/<asset>.
func ReleaseDownloadBase() string {
	return ReleasesURL() + "/download"
}
