# SPDX-License-Identifier: LGPL-2.1-or-later
# Copyright (C) 2026 Dénes Tornyi
#
# Tools for the integration tests that run in the test VM:
#
#   blktest.exe  patterns on raw block devices compared with a model, limits, TRIM, benchmarks, log of flushed
#                writes
#   fsx.exe      random file operations, durability journal, filling a disk, using up memory, handle counts,
#                paging file
#   ejector.exe  asks Windows to safely remove a disk, like the icon in the notification area
#   e4diag.exe   WinExt4's counters and debug log, using its control device
#   fsbench.exe  filesystem benchmark (test P1)
#   btrtest.exe  WinBtrfs' own control codes (snapshots, scrub, balance; tests B4 to B6, B17 to B19, B26, B46, B47 and B62)
#   costs.exe    how long operations take with many files, big directories, fragmented files and free space
#                (tests P9 to P12 and P14)
#   forced.exe   forced writes to existing files, for power cuts (tests B36 and B38)
#   newfiles.exe  new, renamed and deleted files with forced writes, for power cuts (test B39)
#   shared.exe   several writers using the same file: records, SQLite (tests F27 and F28)
#   through.exe  changes that have to be on the disk when the call returns (test F33)
#   lan.exe      a shared directory used through the network and locally at the same time (test F34)
#   habits.exe   behaviour that programs rely on: times, replacing, zeroing, streams, ACLs (test F37)
#   full.exe     writers on a volume that becomes full (test F38)
#   race.exe     programs that create or open the same name at the same time (test F39)
#   pool.exe     requests that might leak kernel memory (test F44)
#   anyreq.exe   requests that no sensible program would make (test F45)
#   deep.exe     a file in thousands of nested directories (test F47)
#   verifydisk.sys  filter that makes requests to a disk fail as if there had been a timeout (test F20)
#
# They're built to build/guest by make build.

cmake_minimum_required(VERSION 3.16)

project(guest_tools C)

if(NOT MINGW)
    message(FATAL_ERROR "the guest tools are built with MinGW-w64 (see the Makefile)")
endif()

set(CMAKE_C_STANDARD 11)

set(folders anyreq blktest btrtest costs e4diag e4test fsbench fsx full habits lan pool race shared through)
set(files deep ejector forced newfiles)
set(narrow costs forced newfiles) # these have main rather than wmain

foreach(tool ${folders})
    file(GLOB sources CONFIGURE_DEPENDS ${tool}/*.c)
    add_executable(${tool} ${sources})
endforeach()

foreach(tool ${files})
    add_executable(${tool} ${tool}.c)
endforeach()

foreach(tool ${folders} ${files})
    target_compile_definitions(${tool} PRIVATE _WIN32_WINNT=0x0A00)
    target_compile_options(${tool} PRIVATE -Wall -Wextra -Wno-unused-parameter -O2)
    target_link_options(${tool} PRIVATE -static -static-libgcc)
    target_link_libraries(${tool} setupapi cfgmgr32 ntdll)

    if(NOT tool IN_LIST narrow)
        target_compile_options(${tool} PRIVATE -municode)
        target_link_options(${tool} PRIVATE -municode)
    endif()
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
