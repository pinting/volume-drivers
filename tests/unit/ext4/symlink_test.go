// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package ext4unit

import "testing"

// TestLinkWithLargeAttribute gives a symlink an attribute whose value needs an inode of its own. Its blocks
// count as the link's, and e2fsck took the target for block numbers if the inode had all of the attributes.
func TestLinkWithLargeAttribute(t *testing.T) {
	walker := buildWalker(t)
	img := createImage(t, "32M", "-O", "ea_inode")

	runEntries(t, walker, img, "create f 644", "symlink link the_target_of_the_link", "setxattr link user.large 9000 1")
	checkImage(t, img, "with a large attribute")

	// each change writes the list of attributes again
	runEntries(t, walker, img, "setxattr link user.small 20 2")
	checkImage(t, img, "with a second attribute")
	runEntries(t, walker, img, "rmxattr link user.small", "mvxattr link user.large user.other")
	checkImage(t, img, "with another name")
	runEntries(t, walker, img, "rmxattr link user.other")
	checkImage(t, img, "without attributes")
}
