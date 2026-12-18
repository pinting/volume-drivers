CC ?= gcc
GO ?= $(shell command -v go 2>/dev/null || echo $(HOME)/.cache/vd-toolchain/root/usr/bin/go)
GIT ?= git

THIRD_PARTY_DIR := 3rd_party

# dm-crypt is part of the upstream Linux kernel (drivers/md/dm-crypt.c),
# so cloning the Linux kernel provides both Linux (fs/ext4, fs/jbd2, fs/btrfs,
# crypto, lib, include, ...) and dm-crypt.
LINUX_REPO ?= https://github.com/torvalds/linux.git
LINUX_DIR := $(THIRD_PARTY_DIR)/linux

CRYPTSETUP_REPO ?= https://gitlab.com/cryptsetup/cryptsetup.git
CRYPTSETUP_DIR := $(THIRD_PARTY_DIR)/cryptsetup

CSV_FILE ?= similarities.csv
CHECK_FLAGS ?=

SIM_SRCS := \
	sim/global.c sim/token.c sim/lex.c sim/stream.c sim/text.c \
	sim/tokenarray.c sim/debug.c sim/utf8.c sim/ForEachFile.c \
	sim/fname.c sim/Malloc.c sim/any_int.c sim/idf.c sim/runs.c \
	sim/percentages.c sim/sim.c sim/options.c sim/newargs.c \
	sim/hash.c sim/compare.c sim/add_run.c sim/pass1.c sim/pass2.c \
	sim/pass3.c sim/properties.c sim/clang.c

SIM_CFLAGS := -DUNIX -DVERSION=\"3.0.5\" -O2

GO_SRCS := go.mod $(wildcard *.go)

.DEFAULT_GOAL := pipeline

bin/sim_c: $(SIM_SRCS)
	@mkdir -p bin
	$(CC) $(SIM_CFLAGS) -o $@ $(SIM_SRCS)

check: $(GO_SRCS)
	$(GO) build -o $@ .

build: bin/sim_c check

$(LINUX_DIR)/.git:
	@mkdir -p $(THIRD_PARTY_DIR)
	@rm -rf $(LINUX_DIR).tmp
	$(GIT) clone --depth 1 $(LINUX_REPO) $(LINUX_DIR).tmp
	@mv $(LINUX_DIR).tmp $(LINUX_DIR)

$(CRYPTSETUP_DIR)/.git:
	@mkdir -p $(THIRD_PARTY_DIR)
	@rm -rf $(CRYPTSETUP_DIR).tmp
	$(GIT) clone --depth 1 $(CRYPTSETUP_REPO) $(CRYPTSETUP_DIR).tmp
	@mv $(CRYPTSETUP_DIR).tmp $(CRYPTSETUP_DIR)

deps: $(LINUX_DIR)/.git $(CRYPTSETUP_DIR)/.git

update-deps: deps
	$(GIT) -C $(LINUX_DIR) pull --ff-only --depth 1
	$(GIT) -C $(CRYPTSETUP_DIR) pull --ff-only --depth 1

pipeline: deps build
	./check --csv $(CSV_FILE) $(CHECK_FLAGS)

run: pipeline

audit: pipeline

unreviewed: build
	./check --csv $(CSV_FILE) --list-unreviewed

test: build
	@mkdir -p bin/gotmp
	GOTMPDIR=$(CURDIR)/bin/gotmp $(GO) test -v ./...
	@rm -rf bin/gotmp

clean:
	rm -rf bin check sim/*.o

distclean: clean
	rm -rf $(LINUX_DIR) $(LINUX_DIR).tmp $(CRYPTSETUP_DIR) $(CRYPTSETUP_DIR).tmp

.PHONY: build deps update-deps pipeline run audit unreviewed test clean distclean
