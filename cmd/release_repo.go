package cmd

import "github.com/elasticclaw/elasticclaw/pkg/install"

// releaseOwner and releaseName return the parts of install.ReleaseRepo, the
// repository that install and upgrade resolve releases from.
func releaseOwner() string { owner, _ := install.ReleaseOwnerRepo(); return owner }
func releaseName() string  { _, name := install.ReleaseOwnerRepo(); return name }
