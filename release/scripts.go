// Package scripts embeds the locally installed version of the replacement
// procedure. The worker never runs shell scripts from downloaded releases.
package scripts

import _ "embed"

//go:embed replace.sh
var Replace string
