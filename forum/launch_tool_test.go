/******************************************************************************
 * Copyright (c) 2025-2026 Bison9 Software                                    *
 * Please see the LICENSE file for details                                    *
 ******************************************************************************/

package forum

import (
	"testing"

	"go.bison9.com/agency/forum/forumfs"
)

// forumfs.LaunchTool names the launch tool as the "forum" suite publishes it.
func TestLaunchToolMatchesPublishedName(t *testing.T) {
	for _, def := range Tools(nil, nil) {
		if "forum_"+def.Name == forumfs.LaunchTool {
			return
		}
	}
	t.Fatalf("no tool in Tools publishes as %q", forumfs.LaunchTool)
}
