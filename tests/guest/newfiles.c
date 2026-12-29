// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// Creates, renames and deletes files, with forced writes in between (test B39). After a power cut the
// directory has to be in the state after one of the steps, which can't be before the last
// acknowledged one. The files must contain everything that was forced to the disk.
//
//   newfiles run DIR SEED ACK    does the steps, and writes the number of each finished forced write
//                                to ACK, which has to be on a different volume
//   newfiles check DIR SEED N    checks the directory. N is the last step that was acknowledged. This
//                                also works on Linux.
//
// The files are in two directories. They get renamed, moved from one to the other, and put in the place
// of other files. Some have a stream. The check on Linux also makes sure that they still have their
// permissions.
//
// The steps are determined by the seed. Files consist of units of 512 bytes, each of which contains
// the number of the step that wrote it.

#define _CRT_SECURE_NO_WARNINGS
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#ifdef _WIN32
#include <windows.h>
#else
#include <dirent.h>
#include <sys/stat.h>
#include <sys/xattr.h>
#endif

#define UNIT 512u
#define MAX_FILES 48
#define MAX_UNITS 640u
#define MAX_STEPS 4000000u
#define SUBFOLDER "d/"
#define AHEAD 3000u // maximum number of steps after the last acknowledged one

enum { CREATE, WRITE, FORCE, REMOVE, RENAME, HIDE, REPLACE, STREAM };

typedef struct {
    char name[24];
    uint32_t size, safe_size; // in units, now and at the time of the last forced write
    uint32_t stamp[MAX_UNITS]; // step that wrote each unit
    uint32_t safe; // step of the last forced write
    int hidden, safe_hidden;
    uint32_t stream; // the step that wrote its stream, or 0
} file;

typedef struct {
    uint64_t state;
    uint32_t step;
    file files[MAX_FILES];
    int num;
    // remaining steps of the current group, in reverse order
    int queue[8], queued, target;
} model;

typedef struct {
    int kind, target;
    int other; // the file that is replaced
    int through; // a rename that has to be on the disk when it returns
    uint32_t start, count;
    char name[24];
} step;

static uint64_t next(model* m) {
    uint64_t z = (m->state += 0x9e3779b97f4a7c15ull);
    z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9ull;
    z = (z ^ (z >> 27)) * 0x94d049bb133111ebull;
    return z ^ (z >> 31);
}

static void push(model* m, int kind) {
    m->queue[m->queued++] = kind;
}

// Chooses the next step. This is either for a new file or for an existing one.
static step choose(model* m) {
    step s = { 0 };
    uint64_t dice;

    if (m->queued == 0) {
        dice = next(m) % 100;

        m->target = -1;

        if (m->num == 0 || (dice < 60 && m->num < MAX_FILES)) { // new file; the last step is pushed first
            if (dice < 20) // like a journal, which gets deleted after the transaction
                push(m, REMOVE);
            else if (dice < 35) // like an editor saving a file
                push(m, REPLACE);

            if (dice % 8 != 0)
                push(m, FORCE);

            if (dice % 9 == 0)
                push(m, HIDE);

            push(m, WRITE);

            if (dice % 3 == 0)
                push(m, WRITE);

            if (dice % 13 == 0) // before the content, as this takes a commit
                push(m, STREAM);

            push(m, CREATE);
        } else {
            m->target = (int)(next(m) % (uint64_t)m->num);

            if (m->num == MAX_FILES || dice >= 90)
                push(m, REMOVE);
            else if (dice >= 80)
                push(m, dice % 2 ? RENAME : REPLACE);
            else {
                push(m, FORCE);
                push(m, WRITE);
            }
        }
    }

    s.kind = m->queue[--m->queued];

    if (s.kind == CREATE)
        m->target = m->num;

    s.target = m->target;

    if (s.kind == REPLACE && m->num < 2)
        s.kind = RENAME;

    if (s.kind == RENAME || s.kind == REPLACE)
        s.through = next(m) % 3 == 0;

    if (s.kind == REPLACE) {
        s.other = (int)(next(m) % (uint64_t)(m->num - 1));
        s.other += s.other >= s.target;
        strcpy(s.name, m->files[s.other].name);
    } else if (s.kind == CREATE || s.kind == RENAME) {
        uint64_t a = next(m);

        sprintf(s.name, a % 2 ? "%sf%u.tmp" : "%sSome file %u", a / 2 % 3 == 0 ? SUBFOLDER : "", m->step);
    } else if (s.kind == WRITE) {
        const file* f = &m->files[s.target];
        uint64_t a = next(m), b = next(m);

        s.count = a % 3 == 0 ? 1 + (uint32_t)(a / 3 % 4) : a % 3 == 1 ? 1 + (uint32_t)(a / 3 % 40) : 8 * (1 + (uint32_t)(a / 3 % 30));
        s.start = b % 2 ? f->size : (uint32_t)(b / 2 % (f->size + 1 + (b % 5 == 0 ? 60 : 0)));

        if (s.start >= MAX_UNITS)
            s.start = 0;

        if (s.start + s.count > MAX_UNITS)
            s.count = MAX_UNITS - s.start;
    }

    return s;
}

static void apply(model* m, const step* s) {
    file* f = &m->files[s->target];

    m->step++;

    switch (s->kind) {
        case CREATE:
            memset(f, 0, sizeof(*f));
            strcpy(f->name, s->name);
            m->num++;
            break;

        case WRITE:
            for (uint32_t i = 0; i < s->count; i++) {
                f->stamp[s->start + i] = m->step;
            }

            if (s->start + s->count > f->size)
                f->size = s->start + s->count;
            break;

        case FORCE:
            f->safe = m->step;
            f->safe_size = f->size;
            f->safe_hidden = f->hidden;
            break;

        case REMOVE:
            m->num--;
            *f = m->files[m->num];
            break;

        case RENAME:
            strcpy(f->name, s->name);
            break;

        case REPLACE:
            strcpy(f->name, s->name);
            m->num--;
            m->files[s->other] = m->files[m->num];
            break;

        case STREAM:
            f->stream = m->step;
            break;

        case HIDE:
            f->hidden = 1;
            break;
    }
}

static void fill(uint8_t* p, uint32_t stamp, uint32_t unit) {
    uint64_t v = ((uint64_t)stamp << 32 | unit) * 0x9e3779b97f4a7c15ull, *w = (uint64_t*)p;

    w[0] = (uint64_t)stamp << 32 | unit;

    for (unsigned i = 1; i < UNIT / 8; i++) {
        w[i] = v ^ (v >> 29) * i;
    }
}

typedef struct {
    char name[256];
    uint64_t size;
    int hidden;
    uint32_t stream; // the step in there, or 0
    int secured; // has permissions of its own
    uint8_t* data;
} found;

static found there[4096];
static int num_there;
static const char* dir;

static void load(found* f) {
    char path[600];
    FILE* h;

    snprintf(path, sizeof(path), "%s/%.255s", dir, f->name);
    h = fopen(path, "rb");
    f->data = calloc(1, (size_t)f->size + UNIT);

    if (!h || fread(f->data, 1, (size_t)f->size, h) != f->size) {
        printf("BAD: %s can't be read\n", f->name);
        exit(1);
    }

    fclose(h);

#ifdef _WIN32
    f->secured = 1;
    strcat(path, ":s");
    h = fopen(path, "rb");

    if (h) {
        if (fread(&f->stream, 1, sizeof(f->stream), h) != sizeof(f->stream))
            f->stream = 0;

        fclose(h);
    }
#else
    char text[32] = "";

    f->secured = getxattr(path, "security.NTACL", NULL, 0) > 0;

    if (getxattr(path, "user.s", &f->stream, sizeof(f->stream)) != sizeof(f->stream))
        f->stream = 0;

    if (getxattr(path, "user.DOSATTRIB", text, sizeof(text) - 1) > 0)
        f->hidden = !!(strtoul(text, NULL, 16) & 2);
#endif
}

static void look_into(const char* folder) {
#ifdef _WIN32
    WIN32_FIND_DATAA d;
    char path[600];
    HANDLE h;

    sprintf(path, "%s\\%s*", dir, folder);
    h = FindFirstFileA(path, &d);

    if (h == INVALID_HANDLE_VALUE) {
        printf("BAD: the directory can't be listed: error %lu\n", GetLastError());
        exit(1);
    }

    do {
        found* f = &there[num_there];

        if (d.dwFileAttributes & FILE_ATTRIBUTE_DIRECTORY)
            continue;

        sprintf(f->name, "%s%s", folder, d.cFileName);
        f->size = (uint64_t)d.nFileSizeHigh << 32 | d.nFileSizeLow;
        f->hidden = !!(d.dwFileAttributes & FILE_ATTRIBUTE_HIDDEN);
        num_there++;
    } while (FindNextFileA(h, &d));

    FindClose(h);
#else
    char name[600];
    DIR* h;
    struct dirent* d;

    sprintf(name, "%s/%s", dir, folder);
    h = opendir(name);

    if (!h) {
        printf("BAD: the directory can't be listed\n");
        exit(1);
    }

    while (h && (d = readdir(h))) {
        char path[600];
        struct stat st;
        found* f = &there[num_there];

        sprintf(path, "%s/%s%s", dir, folder, d->d_name);

        if (stat(path, &st) != 0) {
            printf("BAD: %s has no inode\n", d->d_name);
            exit(1);
        }

        if (!S_ISREG(st.st_mode))
            continue;

        sprintf(f->name, "%s%s", folder, d->d_name);
        f->size = (uint64_t)st.st_size;
        f->hidden = 0;
        num_there++;
    }
#endif
}

static void look(void) {
    look_into("");
    look_into(SUBFOLDER);

    for (int i = 0; i < num_there; i++) {
        load(&there[i]);
    }
}

static const found* find(const char* name) {
    for (int i = 0; i < num_there; i++) {
        if (!strcmp(there[i].name, name))
            return &there[i];
    }

    return NULL;
}

static int same_names(const model* m) {
    if (m->num != num_there)
        return 0;

    for (int i = 0; i < m->num; i++) {
        if (!find(m->files[i].name))
            return 0;
    }

    return 1;
}

// Checks that the file has everything that was forced to the disk, unless a later write has replaced
// it. Other writes can be there or not.
static int right_content(const file* f, char* why) {
    const found* t = find(f->name);

    if (t->size % UNIT != 0 || t->size / UNIT > f->size || t->size / UNIT < f->safe_size) {
        sprintf(why, "%s: %llu bytes instead of %u to %u units", f->name, (unsigned long long)t->size, f->safe_size, f->size);
        return 0;
    }

    if (f->safe && !t->secured) {
        sprintf(why, "%s: its permissions are gone", f->name);
        return 0;
    }

    if (f->safe && f->stream && t->stream != f->stream) {
        sprintf(why, "%s: its stream has %u instead of %u", f->name, t->stream, f->stream);
        return 0;
    }

    if (f->safe && t->hidden != f->hidden && t->hidden != f->safe_hidden) {
        sprintf(why, "%s: its attributes are wrong", f->name);
        return 0;
    }

    for (uint32_t i = 0; i < t->size / UNIT; i++) {
        uint8_t want[UNIT];
        const uint8_t* have = t->data + (size_t)i * UNIT;
        uint32_t stamp = (uint32_t)(*(const uint64_t*)have >> 32);

        memset(want, 0, sizeof(want));

        if (stamp != 0)
            fill(want, stamp, i);

        if (memcmp(have, want, UNIT)) {
            sprintf(why, "%s: unit %u was never written like this", f->name, i);
            return 0;
        }

        // an older stamp is fine if the unit was written after the last forced write
        if (stamp != f->stamp[i] && (f->stamp[i] <= f->safe || stamp > f->stamp[i])) {
            sprintf(why, "%s: unit %u is of step %u instead of %u (forced at %u)", f->name, i, stamp, f->stamp[i], f->safe);
            return 0;
        }
    }

    return 1;
}

static int check(uint64_t seed, uint32_t acked) {
    static model m;
    char why[400] = "";
    int names = 0;

    m.state = seed;
    look();

    while (m.step < acked) {
        step s = choose(&m);
        apply(&m, &s);
    }

    for (uint32_t k = 0; k < AHEAD; k++) {
        step s;

        if (same_names(&m)) {
            int good = 1;

            names++;

            for (int i = 0; i < m.num && good; i++) {
                char what[400];

                good = right_content(&m.files[i], what);

                // the first step that fits is the most likely one
                if (!good && !why[0])
                    strcpy(why, what);
            }

            if (good) {
                printf("step %u acknowledged, the directory is that of step %u with %d files: ALL GOOD\n", acked, m.step, m.num);
                return 0;
            }
        }

        s = choose(&m);
        apply(&m, &s);
    }

    printf("BAD: step %u acknowledged; %d files; the names fit %d steps; %s\n", acked, num_there, names, why);

    for (int i = 0; i < num_there; i++) {
        printf("  %s (%llu)\n", there[i].name, (unsigned long long)there[i].size);
    }

    return 1;
}

#ifdef _WIN32
static void die(const char* what, const model* m) {
    printf("step %u: %s: error %lu\n", m->step, what, GetLastError());
    fflush(stdout);
    ExitProcess(1);
}

static HANDLE open_it(const model* m, const char* name, DWORD how, DWORD flags) {
    char path[700];
    HANDLE h;

    sprintf(path, "%s\\%s", dir, name);
    h = CreateFileA(path, GENERIC_READ | GENERIC_WRITE, 7, NULL, how, flags, NULL);

    if (h == INVALID_HANDLE_VALUE)
        die("opening", m);

    return h;
}

static void perform(const model* m, const step* s) {
    static uint8_t data[MAX_UNITS * UNIT];
    const char* name = s->kind == CREATE ? s->name : m->files[s->target].name;
    char path[600], path2[600];
    DWORD done;
    HANDLE h;

    sprintf(path, "%s\\%s", dir, name);

    switch (s->kind) {
        case CREATE:
            CloseHandle(open_it(m, name, CREATE_NEW, 0));
            break;

        case WRITE:
            for (uint32_t i = 0; i < s->count; i++) {
                fill(data + (size_t)i * UNIT, m->step + 1, s->start + i);
            }

            h = open_it(m, name, OPEN_EXISTING, 0);
            SetFilePointer(h, (LONG)(s->start * UNIT), NULL, FILE_BEGIN);

            if (!WriteFile(h, data, s->count * UNIT, &done, NULL) || done != s->count * UNIT)
                die("writing", m);

            CloseHandle(h);
            break;

        case FORCE:
            h = open_it(m, name, OPEN_EXISTING, 0);

            if (!FlushFileBuffers(h))
                die("flushing", m);

            CloseHandle(h);
            break;

        case REMOVE:
            if (!DeleteFileA(path))
                die("deleting", m);
            break;

        case RENAME:
            sprintf(path2, "%s\\%s", dir, s->name);

            if (!MoveFileExA(path, path2, s->through ? MOVEFILE_WRITE_THROUGH : 0))
                die("renaming", m);
            break;

        case REPLACE:
            sprintf(path2, "%s\\%s", dir, s->name);

            if (!MoveFileExA(path, path2, MOVEFILE_REPLACE_EXISTING | (s->through ? MOVEFILE_WRITE_THROUGH : 0)))
                die("replacing", m);
            break;

        case STREAM: {
            uint32_t stamp = m->step + 1;

            sprintf(path2, "%s:s", name);
            h = open_it(m, path2, CREATE_ALWAYS, 0);

            if (!WriteFile(h, &stamp, sizeof(stamp), &done, NULL) || done != sizeof(stamp))
                die("writing a stream", m);

            // flushing the file itself doesn't include its streams
            if (!FlushFileBuffers(h))
                die("flushing a stream", m);

            CloseHandle(h);
            break;
        }

        case HIDE:
            if (!SetFileAttributesA(path, FILE_ATTRIBUTE_HIDDEN))
                die("hiding", m);
            break;
    }
}

static void run(uint64_t seed, const char* ack) {
    static model m;
    HANDLE a = CreateFileA(ack, GENERIC_WRITE, 7, NULL, CREATE_ALWAYS, 0, NULL);

    m.state = seed;
    char path[600];

    sprintf(path, "%s\\d", dir);
    CreateDirectoryA(dir, NULL);
    CreateDirectoryA(path, NULL);

    while (m.step < MAX_STEPS) {
        step s = choose(&m);

        perform(&m, &s);
        apply(&m, &s);

        if (s.kind == FORCE || s.through) {
            char line[32];
            DWORD done;

            sprintf(line, "%010u\n", m.step);
            SetFilePointer(a, 0, NULL, FILE_BEGIN);

            if (!WriteFile(a, line, 11, &done, NULL))
                die("the note", &m);
        }
    }
}
#endif

int main(int argc, char** argv) {
    if (argc < 5)
        return 2;

    dir = argv[2];

    if (!strcmp(argv[1], "check"))
        return check(strtoull(argv[3], NULL, 10), (uint32_t)strtoul(argv[4], NULL, 10));

#ifdef _WIN32
    run(strtoull(argv[3], NULL, 10), argv[4]);
#endif

    return 0;
}
