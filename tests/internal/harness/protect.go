// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

package harness

import (
	"fmt"
	"os"
	"slices"

	"volume-drivers.test/internal/common/image"
)

// protectedRegion is a part of a disk image that mustn't change.
type protectedRegion struct {
	description string
	image       string
	offset      int64
	length      int64
	hash        string
}

// Protect records the SHA-256 of a region that mustn't change before the end of the test.
func (c *Ctx) Protect(description, img string, offset, length int64) {
	hash, err := image.HashRegion(img, offset, length)

	c.Must(err, "hashing %s", img)

	c.protected = append(c.protected, protectedRegion{
		description: description,
		image:       img,
		offset:      offset,
		length:      length,
		hash:        hash,
	})
}

// DoneWith checks all protected regions of img and deletes the file.
func (c *Ctx) DoneWith(img string) {
	c.checkProtected(img)

	_ = os.Remove(img)
}

// checkProtected checks the protected regions of img, after which they're no longer protected.
func (c *Ctx) checkProtected(img string) {
	for _, region := range c.protected {
		if region.image != img {
			continue
		}

		problem := region.findProblem()

		c.Expect(problem == "", "%s", problem)
	}

	c.protected = slices.DeleteFunc(c.protected, func(r protectedRegion) bool { return r.image == img })
}

// findChangedRegions checks the regions that the test hasn't checked itself. The images of the
// others have been deleted.
func (c *Ctx) findChangedRegions() []string {
	var problems []string

	for _, region := range c.protected {
		if problem := region.findProblem(); problem != "" {
			problems = append(problems, problem)
		}
	}

	return problems
}

func (r protectedRegion) findProblem() string {
	hash, err := image.HashRegion(r.image, r.offset, r.length)

	if err != nil {
		return fmt.Sprintf("protected region of %s: %v", r.description, err)
	}

	if hash != r.hash {
		return "protected region changed: " + r.description
	}

	return ""
}
