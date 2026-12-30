# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi
#
#   make setup      Create Windows for the test VM from $(ISO): vm/windows11.qcow2 (FORCE=1 replaces it)
#
#   make build      Build the drivers into dist/, the guest tools and the test runner
#   make dist       Build, and create ZIP files of dist/ and the source code (named after the commit)
#
#   make start      Build, and boot the VM with the drivers installed (use build/wlvm to control it)
#   make stop       Stop the VM and discard everything it has written
#
#   make check      Run the host tests (FUZZ_SECONDS per fuzz target)
#   make test       Run the integration tests in the VM (TEST_FLAGS)
#   make test-loop  Run all of them repeatedly in the background (tests/queue.txt)
#
#   make clean      Delete the output of builds and the tests' temporary files

# Each recipe is run as a single bash script. They call make rather than $(MAKE), as otherwise
# make -n would run the whole script.
SHELL := bash
.SHELLFLAGS := -euo pipefail -c
.ONESHELL:
.SILENT:
.DEFAULT_GOAL := build

ISO ?= $(CURDIR)/windows.iso
TEST_FLAGS ?=
FUZZ_SECONDS ?= 20

# directories for images and temporary files, from the environment, .env (see .env.template) or here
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
	cp install/install.bat install/uninstall.bat install/README.txt LICENSE $(DIST)/
	cmake -G Ninja -DCMAKE_SYSTEM_NAME=Windows -DCMAKE_C_COMPILER=x86_64-w64-mingw32-gcc -DCMAKE_BUILD_TYPE=Release \
		-S tests/guest -B build/guest >/dev/null
	cmake --build build/guest
	# the test driver for F20, signed like WinLUKS (test signing is enabled in the VM)
	osslsigncode sign -certs luks/build/test-signing.crt -key luks/build/test-signing.key -h sha256 \
		-in build/guest/verifydisk.sys -out build/guest/verifydisk.signed >/dev/null
	mv build/guest/verifydisk.signed build/guest/verifydisk.sys
	(cd tests && go vet ./... && go build -o ../build/ ./cmd/wltest ./cmd/wlvm ./cmd/wlqueue)
	(cd tests && export GOOS=windows GOARCH=amd64 && go vet ./cmd/wlagent && go build -trimpath -ldflags '-s -w' -o ../build/guest/ ./cmd/wlagent)

dist: build
	id=$$(git rev-parse --short HEAD)
	[ -z "$$(git status --porcelain)" ] || id=$$id-dirty
	(cd $(DIST) && cmake -E tar cf ../$$id.zip --format=zip *)
	# the licences require us to provide the source code, and GitHub's own archives don't include the submodules
	git ls-files --recurse-submodules > build/source.txt
	cmake -E tar cf $$id-source.zip --format=zip --files-from=build/source.txt
	ls -l $$id.zip $$id-source.zip

check:
	mkdir -p $(WLTEST_WORK)/gotmp $(TMPDIR)
	BIN_DIR=$(WLTEST_WORK)/bin/host_tests WORK=$(WLTEST_WORK)/host_tests bash tests/unit/run_host_tests.sh
	# GOTMPDIR is only for the test binaries. The tests' own temporary files should go to TMPDIR, but
	# t.TempDir would also use GOTMPDIR if it's set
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
	# only delete what's definitely ours, as .env can contain any directory
	for d in $(WLTEST_WORK) $(WLTEST_RAM); do
		case $$d in */volume-drivers) rm -rf "$$d" ;; *) echo "$$d stays: it isn't called volume-drivers" ;; esac
	done
	make -C luks clean
	make -C ext4 clean
	make -C btrfs clean
