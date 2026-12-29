// SPDX-License-Identifier: LGPL-2.1-or-later
// Copyright (C) 2026 Dénes Tornyi

// A libFuzzer target for the JSON parser in libluks. If it accepts the input, we call all of the
// accessors used by the header parser on every node.

#include "luks_user.h"

#include <stdint.h>
#include <string.h>

#define DEEPEST 64

static void look_up(const luks_json* object, const char* name) {
    int64_t number;
    uint64_t text_number;

    luks_json_get(object, name);
    luks_json_get_string(object, name);
    luks_json_get_int(object, name, &number);
    luks_json_get_u64_string(object, name, &text_number);
}

static void walk(const luks_json* node, int depth) {
    static volatile size_t sink;

    for (; node; node = node->next) {
        if (node->key)
            look_up(node, node->key);

        if (node->type == LUKS_JSON_STRING && node->str)
            sink += strlen(node->str);

        if (node->type == LUKS_JSON_OBJECT) {
            look_up(node, "keyslots");
            look_up(node, "type");
            look_up(node, "priority");
            look_up(node, "offset");
        }

        if (depth < DEEPEST)
            walk(node->child, depth + 1);
    }
}

int LLVMFuzzerTestOneInput(const uint8_t* data, size_t size) {
    luks_json_doc document = { 0 };
    char error[128];

    walk(luks_json_parse(&document, (const char*)data, size, error, sizeof(error)), 0);
    luks_json_free(&document);

    return 0;
}
