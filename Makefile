# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi
#
#   make setup      Make the test VM's Windows from $(ISO): vm/windows11.qcow2 (FORCE=1 makes it anew)
#
#   make build      Build the drivers into dist/, the guest tools and the test runner
#   make dist       Build, and zip dist/ and the source code (named after the commit)
#
#   make start      Build, and boot the VM with the drivers installed (build/wlvm works on it)
#   make stop       End the VM; all that it wrote is gone
#
#   make check      Run the host tests (FUZZ_SECONDS per fuzz target)
#   make test       Run the integration tests in the VM (TEST_FLAGS)
#   make test-loop  Run all of them in the background, round after round (tests/queue.txt)
#
#   make clean      Remove build outputs and scratch test data

# Each recipe runs as one bash script. Recipes call make, not $(MAKE): make -n would run
# a whole script that mentions $(MAKE).
SHELL := bash
.SHELLFLAGS := -euo pipefail -c
.ONESHELL:
.SILENT:
.DEFAULT_GOAL := build

ISO ?= $(CURDIR)/windows.iso
TEST_FLAGS ?=
FUZZ_SECONDS ?= 20

# where images and temporary files go: as in the environment, .env (see .env.template) or here
from_env = $(or $(shell sed -n 's/^$(1)=//p' .env 2>/dev/null),$(2))
WLTEST_WORK ?= $(call from_env,WLTEST_WORK,/tmp/volume-drivers)
WLTEST_RAM ?= $(call from_env,WLTEST_RAM,/tmp/volume-drivers)
TMPDIR ?= $(call from_env,TMPDIR,/tmp)
GOCACHE ?= $(TMPDIR)/go-build
export WLTEST_WORK WLTEST_RAM TMPDIR GOCACHE

DIST := dist

.PHONY: build dist check test test-loop setup start stop clean

build:
	[ -f btrfs/src/zstd/lib/zstd.h ] || { echo "The drivers' sources are missing: git submodule update --init --recursive" >&2; exit 1; }
	for d in luks ext4 btrfs; do
		make -C $$d
		mkdir -p $(DIST)/$$d
		cp -r $$d/dist/. $$d/LICENSE $(DIST)/$$d/
	done
	cp install/install.bat install/README.txt LICENSE $(DIST)/
	cmake -G Ninja -DCMAKE_SYSTEM_NAME=Windows -DCMAKE_C_COMPILER=x86_64-w64-mingw32-gcc -DCMAKE_BUILD_TYPE=Release \
		-S tests/guest -B build/guest >/dev/null
	cmake --build build/guest
	# the test driver of F20, signed like WinLUKS (the VM has test signing on)
	osslsigncode sign -certs luks/build/test-signing.crt -key luks/build/test-signing.key -h sha256 \
		-in build/guest/verifydisk.sys -out build/guest/verifydisk.signed >/dev/null
	mv build/guest/verifydisk.signed build/guest/verifydisk.sys
	(cd tests && go vet ./... && go build -o ../build/ ./cmd/wltest ./cmd/wlvm ./cmd/wlqueue)
	(cd tests && export GOOS=windows GOARCH=amd64 && go vet ./cmd/wlagent && go build -trimpath -ldflags '-s -w' -o ../build/guest/ ./cmd/wlagent)

dist: build
	id=$$(git rev-parse --short HEAD)
	[ -z "$$(git status --porcelain)" ] || id=$$id-dirty
	(cd $(DIST) && cmake -E tar cf ../$$id.zip --format=zip *)
	# the licences want the source code next to the drivers; GitHub's own archives lack the submodules
	git ls-files --recurse-submodules > build/source.txt
	cmake -E tar cf $$id-source.zip --format=zip --files-from=build/source.txt
	ls -l $$id.zip $$id-source.zip

check:
	mkdir -p $(WLTEST_WORK)/gotmp $(TMPDIR)
	BIN_DIR=$(WLTEST_WORK)/bin/host_tests WORK=$(WLTEST_WORK)/host_tests bash tests/unit/run_host_tests.sh
	# GOTMPDIR is for the test binaries alone: the tests' own temporary files, which t.TempDir
	# puts there too if it is set, belong in TMPDIR
	(cd tests && GOTMPDIR=$(WLTEST_WORK)/gotmp go test -exec "env -u GOTMPDIR" ./...)
	FUZZ_BIN=$(WLTEST_WORK)/bin/fuzz FUZZ_OUT=$(WLTEST_WORK)/fuzz bash tests/fuzz/run_fuzz.sh $(FUZZ_SECONDS) $(WLTEST_WORK)/host_tests/images

test: build
	[ -f vm/windows11.qcow2 ] || make setup
	build/wltest run $(TEST_FLAGS)

test-loop: build
	[ -f vm/windows11.qcow2 ] || make setup
	build/wlqueue start
	echo "Progress: build/wlqueue state. To stop: build/wlqueue stop"

setup: build
	[ -f vm/windows11.qcow2 ] && [ -z "$(FORCE)" ] && { echo "vm/windows11.qcow2 is there (FORCE=1 makes it anew)."; exit 0; }
	build/wlvm audit >/dev/null
	[ -f "$(ISO)" ] || { echo "$(ISO) not found: put a Windows 11 ISO there or set ISO=" >&2; exit 1; }
	build/wlvm image "$(ISO)"

start: build
	[ -f vm/windows11.qcow2 ] || make setup
	build/wltest install

stop:
	build/wlvm stop

clean:
	rm -rf build
	# (only what is ours for sure: .env may name any directory)
	for d in $(WLTEST_WORK) $(WLTEST_RAM); do
		case $$d in */volume-drivers) rm -rf "$$d" ;; *) echo "$$d stays: it isn't called volume-drivers" ;; esac
	done
	make -C luks clean
	make -C ext4 clean
	make -C btrfs clean
