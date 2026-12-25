# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi
#
# The integration suite's guest tools (they run in the test VM):
#   blktest.exe  raw block patterns against a model, edges, TRIM, benchmarks, an ack log
#   fsx.exe      file exerciser, durability journal, fill, memory hog, handle counts, paging file
#   ejector.exe  asks for a disk's safe removal, as the tray icon does
#   e4diag.exe   WinExt4's counters and debug log (its control device)
#   fsbench.exe  file system benchmark (test P1)
#   btrtest.exe  WinBtrfs' own control codes (snapshots, scrub, balance; tests B4 to B6, B17 to B19 and B26)
#   shared.exe   many writers on one file: records, SQLite (tests F27 and F28)
#   through.exe  changes that have to be on the disk when the call returns (test F33)
#   lan.exe      a shared folder, used through the share and locally at once (test F34)
#   habits.exe   what programs take for granted: times, replacing, zeroing, streams, ACLs (test F37)
#   full.exe     writers on a volume that gets full (test F38)
#   race.exe     programs that create or open one name at the same moment (test F39)
#   pool.exe     requests that may leave memory of the kernel behind (test F44)
#   anyreq.exe   requests as no sensible program makes them (test F45)
#   verifydisk.sys  a filter that answers a disk's requests as after a timeout (test F20)
# Built by make build into build/guest.

cmake_minimum_required(VERSION 3.16)

project(guest_tools C)

if(NOT MINGW)
    message(FATAL_ERROR "the guest tools are built with MinGW-w64 (see the Makefile)")
endif()

set(CMAKE_C_STANDARD 11)

set(folders anyreq blktest btrtest e4diag e4test fsbench fsx full habits lan pool race shared through)
set(files ejector)

foreach(tool ${folders})
    file(GLOB sources CONFIGURE_DEPENDS ${tool}/*.c)
    add_executable(${tool} ${sources})
endforeach()

foreach(tool ${files})
    add_executable(${tool} ${tool}.c)
endforeach()

foreach(tool ${folders} ${files})
    target_compile_definitions(${tool} PRIVATE _WIN32_WINNT=0x0A00)
    target_compile_options(${tool} PRIVATE -Wall -Wextra -Wno-unused-parameter -O2 -municode)
    target_link_options(${tool} PRIVATE -municode -static -static-libgcc)
    target_link_libraries(${tool} setupapi cfgmgr32 ntdll)
endforeach()

add_library(verifydisk SHARED verifydisk.c)
set_target_properties(verifydisk PROPERTIES PREFIX "" SUFFIX ".sys")
target_include_directories(verifydisk PRIVATE /usr/x86_64-w64-mingw32/include/ddk)
target_compile_definitions(verifydisk PRIVATE NTDDI_VERSION=0x0A000000 _WIN32_WINNT=0x0A00)
target_compile_options(verifydisk PRIVATE -Wall -Wextra -O2 -fno-builtin -ffreestanding -fno-stack-protector -mno-red-zone)
target_link_libraries(verifydisk ntoskrnl)
target_link_options(verifydisk PRIVATE -nostdlib -Wl,--subsystem,native -Wl,--entry,DriverEntry
    -Wl,--file-alignment,0x1000 -Wl,--section-alignment,0x1000 -Wl,--exclude-all-symbols
    -Wl,--dynamicbase -Wl,--nxcompat -Wl,--image-base,0x140000000)
