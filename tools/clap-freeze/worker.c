/* A CLAP and VST3 worker. Loading a plugin never puts it in Cicada's audio
 * callback or in Studio's process. The worker owns the whole plugin lifecycle.
 */
#include <clap/clap.h>
#include <clap/ext/params.h>
#include <clap/ext/render.h>
#include <clap/ext/thread-check.h>
#include <ctype.h>
#include <math.h>
#include <stdatomic.h>
#include <stdint.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include "platform.h"
#include "transport.h"
#include "automation.h"

enum { block_size = 512, max_ports = 16, max_param_overrides = 128 };

struct scheduled_event {
    uint64_t frame;
    uint32_t id;
    union {
        clap_event_midi_t midi;
        clap_event_note_t note;
    } data;
};

struct event_block {
    struct scheduled_event *events;
    uint32_t count;
    bool clap_notes;
    const clap_event_param_value_t *param_events;
    uint32_t param_count;
};

struct param_override_spec {
    const char *raw;
    char *id_str;
    double value;
    clap_id resolved_id;
    void *cookie;
};

enum thread_role { worker_other, worker_main, worker_audio };
static _Thread_local enum thread_role thread_role;

struct host_state {
    atomic_bool callback_requested;
    atomic_bool restart_requested;
};

static int fail(const char *message) {
    fprintf(stderr, "plugin worker: %s\n", message);
    return 1;
}

static bool CLAP_ABI host_is_main(const clap_host_t *host) {
    (void)host;
    return thread_role == worker_main;
}

static bool CLAP_ABI host_is_audio(const clap_host_t *host) {
    (void)host;
    return thread_role == worker_audio;
}

static void CLAP_ABI host_params_rescan(const clap_host_t *host, clap_param_rescan_flags flags) {
    (void)host;
    (void)flags;
}

static void CLAP_ABI host_params_clear(const clap_host_t *host, clap_id param_id, clap_param_clear_flags flags) {
    (void)host;
    (void)param_id;
    (void)flags;
}

static void CLAP_ABI host_params_request_flush(const clap_host_t *host) {
    (void)host;
}

static void CLAP_ABI host_latency_changed(const clap_host_t *host) {
    (void)host;
}

static void CLAP_ABI host_state_mark_dirty(const clap_host_t *host) {
    (void)host;
}

static const void *CLAP_ABI host_extension(const clap_host_t *host, const char *id) {
    (void)host;
    static const clap_host_thread_check_t threads = {.is_main_thread = host_is_main, .is_audio_thread = host_is_audio};
    static const clap_host_params_t params = {
        .rescan = host_params_rescan,
        .clear = host_params_clear,
        .request_flush = host_params_request_flush,
    };
    static const clap_host_latency_t latency = {.changed = host_latency_changed};
    static const clap_host_state_t state = {.mark_dirty = host_state_mark_dirty};
    if (strcmp(id, CLAP_EXT_THREAD_CHECK) == 0)
        return &threads;
    if (strcmp(id, CLAP_EXT_PARAMS) == 0)
        return &params;
    if (strcmp(id, CLAP_EXT_LATENCY) == 0)
        return &latency;
    if (strcmp(id, CLAP_EXT_STATE) == 0)
        return &state;
    return NULL;
}

static void CLAP_ABI host_callback(const clap_host_t *host) {
    atomic_store(&((struct host_state *)host->host_data)->callback_requested, true);
}

static void CLAP_ABI host_restart(const clap_host_t *host) {
    atomic_store(&((struct host_state *)host->host_data)->restart_requested, true);
}

static void CLAP_ABI host_process(const clap_host_t *host) {
    (void)host; /* The offline worker already processes every scheduled block. */
}

static uint32_t CLAP_ABI event_count(const clap_input_events_t *list) {
    const struct event_block *block = list->ctx;
    return block->param_count + block->count;
}

static const clap_event_header_t *CLAP_ABI event_at(const clap_input_events_t *list, uint32_t i) {
    const struct event_block *block = list->ctx;
    if (i < block->param_count)
        return &block->param_events[i].header;
    uint32_t note_idx = i - block->param_count;
    if (note_idx >= block->count)
        return NULL;
    return block->clap_notes ? &block->events[note_idx].data.note.header : &block->events[note_idx].data.midi.header;
}

static uint32_t CLAP_ABI param_only_count(const clap_input_events_t *list) {
    const struct event_block *block = list->ctx;
    return block->param_count;
}

static const clap_event_header_t *CLAP_ABI param_only_at(const clap_input_events_t *list, uint32_t i) {
    const struct event_block *block = list->ctx;
    if (i >= block->param_count)
        return NULL;
    return &block->param_events[i].header;
}

static bool CLAP_ABI discard_event(const clap_output_events_t *list, const clap_event_header_t *event) {
    (void)list;
    (void)event;
    return true;
}

static int64_t CLAP_ABI read_state(const clap_istream_t *stream, void *buffer, uint64_t size) {
    FILE *file = stream->ctx;
    size_t n = fread(buffer, 1, size, file);
    return ferror(file) ? -1 : (int64_t)n;
}

static int64_t CLAP_ABI write_state(const clap_ostream_t *stream, const void *buffer, uint64_t size) {
    FILE *file = stream->ctx;
    size_t n = fwrite(buffer, 1, size, file);
    return ferror(file) ? -1 : (int64_t)n;
}

static bool transfer_state(const clap_plugin_t *plugin, const clap_plugin_state_t *state,
                           const char *path, bool writing) {
    FILE *file = open_file(path, writing ? "wb" : "rb");
    if (!file)
        return false;
    bool ok;
    if (writing) {
        const clap_ostream_t stream = {.ctx = file, .write = write_state};
        ok = state->save(plugin, &stream);
    } else {
        const clap_istream_t stream = {.ctx = file, .read = read_state};
        ok = state->load(plugin, &stream);
    }
    return fclose(file) == 0 && ok;
}

static void json_string(const char *value) {
    putchar('"');
    for (const unsigned char *c = (const unsigned char *)value; c && *c; ++c) {
        if (*c == '"' || *c == '\\')
            putchar('\\');
        if (*c < 32)
            printf("\\u%04x", *c);
        else
            putchar(*c);
    }
    putchar('"');
}

static void json_number(double v) {
    if (!isfinite(v))
        printf("0");
    else
        printf("%.17g", v);
}

static void print_param_flags(clap_param_info_flags flags) {
    static const struct {
        clap_param_info_flags bit;
        const char *name;
    } flag_table[] = {
        {CLAP_PARAM_IS_STEPPED, "stepped"},
        {CLAP_PARAM_IS_PERIODIC, "periodic"},
        {CLAP_PARAM_IS_HIDDEN, "hidden"},
        {CLAP_PARAM_IS_READONLY, "readonly"},
        {CLAP_PARAM_IS_BYPASS, "bypass"},
        {CLAP_PARAM_IS_AUTOMATABLE, "automatable"},
        {CLAP_PARAM_IS_AUTOMATABLE_PER_NOTE_ID, "automatable_per_note_id"},
        {CLAP_PARAM_IS_AUTOMATABLE_PER_KEY, "automatable_per_key"},
        {CLAP_PARAM_IS_AUTOMATABLE_PER_CHANNEL, "automatable_per_channel"},
        {CLAP_PARAM_IS_AUTOMATABLE_PER_PORT, "automatable_per_port"},
        {CLAP_PARAM_IS_MODULATABLE, "modulatable"},
        {CLAP_PARAM_IS_MODULATABLE_PER_NOTE_ID, "modulatable_per_note_id"},
        {CLAP_PARAM_IS_MODULATABLE_PER_KEY, "modulatable_per_key"},
        {CLAP_PARAM_IS_MODULATABLE_PER_CHANNEL, "modulatable_per_channel"},
        {CLAP_PARAM_IS_MODULATABLE_PER_PORT, "modulatable_per_port"},
        {CLAP_PARAM_REQUIRES_PROCESS, "requires_process"},
        {CLAP_PARAM_IS_ENUM, "enum"},
    };
    putchar('[');
    bool first = true;
    for (size_t i = 0; i < sizeof(flag_table) / sizeof(flag_table[0]); ++i) {
        if (flags & flag_table[i].bit) {
            if (!first)
                putchar(',');
            first = false;
            json_string(flag_table[i].name);
        }
    }
    putchar(']');
}

static void print_plugin_parameters(const clap_plugin_t *plugin) {
    const clap_plugin_params_t *params = plugin->get_extension(plugin, CLAP_EXT_PARAMS);
    putchar('[');
    if (params && params->count && params->get_info) {
        uint32_t count = params->count(plugin);
        if (count > 4096)
            count = 4096;
        bool first = true;
        for (uint32_t i = 0; i < count; ++i) {
            clap_param_info_t info = {0};
            if (!params->get_info(plugin, i, &info))
                continue;
            double value = info.default_value;
            if (params->get_value)
                (void)params->get_value(plugin, info.id, &value);
            char display[256] = {0};
            if (params->value_to_text) {
                if (!params->value_to_text(plugin, info.id, value, display, sizeof(display)))
                    display[0] = '\0';
                display[sizeof(display) - 1] = '\0';
            }
            if (!first)
                putchar(',');
            first = false;
            printf("{\"id\":%u", (unsigned)info.id);
            printf(",\"name\":"); json_string(info.name);
            printf(",\"module\":"); json_string(info.module);
            printf(",\"min\":"); json_number(info.min_value);
            printf(",\"max\":"); json_number(info.max_value);
            printf(",\"default\":"); json_number(info.default_value);
            printf(",\"value\":"); json_number(value);
            printf(",\"display\":"); json_string(display);
            printf(",\"flags\":"); print_param_flags(info.flags);
            printf(",\"flags_raw\":%u", (unsigned)info.flags);
            printf(",\"is_stepped\":%s", (info.flags & CLAP_PARAM_IS_STEPPED) ? "true" : "false");
            printf(",\"is_hidden\":%s", (info.flags & CLAP_PARAM_IS_HIDDEN) ? "true" : "false");
            printf(",\"is_readonly\":%s", (info.flags & CLAP_PARAM_IS_READONLY) ? "true" : "false");
            printf(",\"is_bypass\":%s", (info.flags & CLAP_PARAM_IS_BYPASS) ? "true" : "false");
            printf(",\"is_automatable\":%s", (info.flags & CLAP_PARAM_IS_AUTOMATABLE) ? "true" : "false");
            printf(",\"is_enum\":%s", (info.flags & CLAP_PARAM_IS_ENUM) ? "true" : "false");
            putchar('}');
        }
    }
    putchar(']');
}

static void print_descriptor_fields(const clap_plugin_descriptor_t *descriptor) {
    printf("\"id\":"); json_string(descriptor->id);
    printf(",\"name\":"); json_string(descriptor->name);
    printf(",\"vendor\":"); json_string(descriptor->vendor);
    printf(",\"version\":"); json_string(descriptor->version);
    printf(",\"features\":[");
    for (uint32_t j = 0; descriptor->features && j < 128 && descriptor->features[j]; ++j) {
        if (j)
            putchar(',');
        json_string(descriptor->features[j]);
    }
    putchar(']');
}

static int list_plugins(const clap_plugin_factory_t *factory) {
    uint32_t count = factory->get_plugin_count(factory);
    if (count > 1024)
        return fail("too many plugin descriptors in one file");
    printf("{\"plugins\":[");
    bool first = true;
    for (uint32_t i = 0; i < count; ++i) {
        const clap_plugin_descriptor_t *descriptor = factory->get_plugin_descriptor(factory, i);
        if (!descriptor || !descriptor->id || !descriptor->id[0])
            continue;
        if (!first)
            putchar(',');
        first = false;
        putchar('{');
        print_descriptor_fields(descriptor);
        putchar('}');
    }
    puts("]}");
    return 0;
}

static clap_host_t make_host(struct host_state *state) {
    return (clap_host_t){
        .clap_version = CLAP_VERSION_INIT,
        .host_data = state,
        .name = "Cicada Freeze",
        .vendor = "Cicada",
        .url = "https://github.com/odvcencio/cicada",
        .version = "1",
        .get_extension = host_extension,
        .request_restart = host_restart,
        .request_process = host_process,
        .request_callback = host_callback,
    };
}

static int inspect_params(const clap_plugin_factory_t *factory, const char *plugin_id) {
    struct host_state host_state = {0};
    const clap_host_t host = make_host(&host_state);
    if (plugin_id && plugin_id[0] && strcmp(plugin_id, "-") != 0) {
        const clap_plugin_t *plugin = factory->create_plugin(factory, &host, plugin_id);
        if (!plugin || !plugin->init(plugin))
            return fail("could not initialize the requested plugin ID");
        printf("{\"plugin_id\":");
        json_string(plugin_id);
        printf(",\"parameters\":");
        print_plugin_parameters(plugin);
        puts("}");
        plugin->destroy(plugin);
        return 0;
    }
    uint32_t count = factory->get_plugin_count(factory);
    if (count > 1024)
        return fail("too many plugin descriptors in one file");
    printf("{\"plugins\":[");
    bool first = true;
    for (uint32_t i = 0; i < count; ++i) {
        const clap_plugin_descriptor_t *descriptor = factory->get_plugin_descriptor(factory, i);
        if (!descriptor || !descriptor->id || !descriptor->id[0])
            continue;
        const clap_plugin_t *plugin = factory->create_plugin(factory, &host, descriptor->id);
        if (!plugin || !plugin->init(plugin))
            return fail("could not initialize a plugin descriptor for parameter inspection");
        if (!first)
            putchar(',');
        first = false;
        putchar('{');
        print_descriptor_fields(descriptor);
        printf(",\"parameters\":");
        print_plugin_parameters(plugin);
        putchar('}');
        plugin->destroy(plugin);
    }
    puts("]}");
    return 0;
}

static bool streq_ci(const char *a, const char *b) {
    if (!a || !b)
        return false;
    while (*a && *b) {
        if (tolower((unsigned char)*a) != tolower((unsigned char)*b))
            return false;
        ++a;
        ++b;
    }
    return *a == '\0' && *b == '\0';
}

static bool parse_param_override(const char *spec, struct param_override_spec *out) {
    const char *eq = strchr(spec, '=');
    if (!eq || eq == spec || eq[1] == '\0')
        return false;
    size_t len = (size_t)(eq - spec);
    char *id_copy = malloc(len + 1);
    if (!id_copy)
        return false;
    memcpy(id_copy, spec, len);
    id_copy[len] = '\0';
    char *endptr = NULL;
    double value = strtod(eq + 1, &endptr);
    if (!endptr || *endptr != '\0' || !isfinite(value)) {
        free(id_copy);
        return false;
    }
    out->raw = spec;
    out->id_str = id_copy;
    out->value = value;
    out->resolved_id = CLAP_INVALID_ID;
    out->cookie = NULL;
    return true;
}

static void free_param_overrides(struct param_override_spec *specs, uint32_t count) {
    for (uint32_t i = 0; i < count; ++i)
        free(specs[i].id_str);
}

static bool resolve_and_apply_params(const clap_plugin_t *plugin, struct param_override_spec *specs,
                                     uint32_t count, clap_event_param_value_t *events) {
    if (count == 0)
        return true;
    const clap_plugin_params_t *params = plugin->get_extension(plugin, CLAP_EXT_PARAMS);
    if (!params || !params->count || !params->get_info)
        return false;
    uint32_t pcount = params->count(plugin);
    if (pcount > 4096)
        pcount = 4096;
    for (uint32_t i = 0; i < count; ++i) {
        bool is_numeric = specs[i].id_str[0] != '\0';
        for (const char *c = specs[i].id_str; *c; ++c) {
            if (!isdigit((unsigned char)*c)) {
                is_numeric = false;
                break;
            }
        }
        unsigned long numeric_id = is_numeric ? strtoul(specs[i].id_str, NULL, 10) : 0;
        bool matched = false;
        for (uint32_t p = 0; p < pcount; ++p) {
            clap_param_info_t info = {0};
            if (!params->get_info(plugin, p, &info))
                continue;
            bool match = is_numeric ? ((unsigned long)info.id == numeric_id) : streq_ci(specs[i].id_str, info.name);
            if (!match)
                continue;
            if ((info.flags & CLAP_PARAM_IS_READONLY) ||
                specs[i].value < info.min_value || specs[i].value > info.max_value)
                return false;
            specs[i].resolved_id = info.id;
            specs[i].cookie = info.cookie;
            matched = true;
            break;
        }
        if (!matched)
            return false;
        events[i] = (clap_event_param_value_t){
            .header = {
                .size = sizeof(clap_event_param_value_t),
                .time = 0,
                .space_id = CLAP_CORE_EVENT_SPACE_ID,
                .type = CLAP_EVENT_PARAM_VALUE,
                .flags = 0,
            },
            .param_id = specs[i].resolved_id,
            .cookie = specs[i].cookie,
            .note_id = -1,
            .port_index = -1,
            .channel = -1,
            .key = -1,
            .value = specs[i].value,
        };
    }
    if (params->flush) {
        struct event_block flush_block = {.param_events = events, .param_count = count};
        clap_input_events_t in = {.ctx = &flush_block, .size = param_only_count, .get = param_only_at};
        clap_output_events_t out = {.try_push = discard_event};
        params->flush(plugin, &in, &out);
    }
    return true;
}

static int run_effect(const clap_plugin_factory_t *factory, int argc, char **argv) {
    const char *plugin_id = NULL;
    const char *in_path = NULL;
    const char *out_path = NULL;
    const char *state_in = NULL;
    const char *state_out = NULL;
    uint32_t rate = 48000;
    uint64_t tail_frames = 0;
    struct param_override_spec overrides[max_param_overrides] = {0};
    uint32_t override_count = 0;

    for (int i = 0; i < argc; ++i) {
        if (strcmp(argv[i], "-plugin") == 0 || strcmp(argv[i], "--plugin") == 0) {
            if (++i >= argc) { free_param_overrides(overrides, override_count); return fail("-plugin requires a value"); }
        } else if (strcmp(argv[i], "-id") == 0 || strcmp(argv[i], "--id") == 0) {
            if (++i >= argc) { free_param_overrides(overrides, override_count); return fail("-id requires a value"); }
            plugin_id = argv[i];
        } else if (strcmp(argv[i], "-in") == 0 || strcmp(argv[i], "--in") == 0) {
            if (++i >= argc) { free_param_overrides(overrides, override_count); return fail("-in requires a value"); }
            in_path = argv[i];
        } else if (strcmp(argv[i], "-out") == 0 || strcmp(argv[i], "--out") == 0) {
            if (++i >= argc) { free_param_overrides(overrides, override_count); return fail("-out requires a value"); }
            out_path = argv[i];
        } else if (strcmp(argv[i], "-state") == 0 || strcmp(argv[i], "--state") == 0) {
            if (++i >= argc) { free_param_overrides(overrides, override_count); return fail("-state requires a value"); }
            state_in = argv[i];
        } else if (strcmp(argv[i], "-state-out") == 0 || strcmp(argv[i], "--state-out") == 0) {
            if (++i >= argc) { free_param_overrides(overrides, override_count); return fail("-state-out requires a value"); }
            state_out = argv[i];
        } else if (strcmp(argv[i], "-rate") == 0 || strcmp(argv[i], "--rate") == 0) {
            if (++i >= argc) { free_param_overrides(overrides, override_count); return fail("-rate requires a value"); }
            unsigned long r = strtoul(argv[i], NULL, 10);
            if (r < 8000 || r > 192000) { free_param_overrides(overrides, override_count); return fail("invalid sample rate"); }
            rate = (uint32_t)r;
        } else if (strcmp(argv[i], "-tail-frames") == 0 || strcmp(argv[i], "--tail-frames") == 0) {
            if (++i >= argc) { free_param_overrides(overrides, override_count); return fail("-tail-frames requires a value"); }
            tail_frames = strtoull(argv[i], NULL, 10);
        } else if (strcmp(argv[i], "-param") == 0 || strcmp(argv[i], "--param") == 0) {
            if (++i >= argc) { free_param_overrides(overrides, override_count); return fail("-param requires id=value"); }
            if (override_count >= max_param_overrides) { free_param_overrides(overrides, override_count); return fail("too many -param overrides"); }
            if (!parse_param_override(argv[i], &overrides[override_count])) {
                free_param_overrides(overrides, override_count);
                return fail("invalid -param id=value specification");
            }
            ++override_count;
        } else {
            free_param_overrides(overrides, override_count);
            return fail("unknown argument in -effect mode");
        }
    }

    if (!plugin_id || !plugin_id[0] || !in_path || !out_path) {
        free_param_overrides(overrides, override_count);
        return fail("-effect requires -plugin, -id, -in, and -out");
    }
    if (tail_frames > (uint64_t)rate * 30) {
        free_param_overrides(overrides, override_count);
        return fail("effect tail exceeds thirty seconds");
    }

    FILE *in_file = open_file(in_path, "rb");
    if (!in_file) {
        free_param_overrides(overrides, override_count);
        return fail("cannot open effect audio input");
    }
    if (fseek(in_file, 0, SEEK_END) != 0) {
        fclose(in_file);
        free_param_overrides(overrides, override_count);
        return fail("cannot measure effect audio input");
    }
    long in_bytes_long = ftell(in_file);
    if (in_bytes_long <= 0 || (in_bytes_long % 8) != 0 || fseek(in_file, 0, SEEK_SET) != 0) {
        fclose(in_file);
        free_param_overrides(overrides, override_count);
        return fail("invalid stereo float32 audio input size");
    }
    uint64_t input_frames = (uint64_t)in_bytes_long / 8;
    if (input_frames == 0 || input_frames > (uint64_t)rate * 300 || input_frames + tail_frames > (uint64_t)rate * 330) {
        fclose(in_file);
        free_param_overrides(overrides, override_count);
        return fail("effect audio input exceeds five minute limit");
    }

    struct host_state host_state = {0};
    const clap_host_t host = make_host(&host_state);
    const clap_plugin_t *plugin = factory->create_plugin(factory, &host, plugin_id);
    if (!plugin || !plugin->init(plugin)) {
        fclose(in_file);
        free_param_overrides(overrides, override_count);
        return fail("could not initialize the requested plugin ID");
    }

    const clap_plugin_state_t *state = plugin->get_extension(plugin, CLAP_EXT_STATE);
    if (state_in && state_in[0] && strcmp(state_in, "-") != 0 && (!state || !transfer_state(plugin, state, state_in, false))) {
        fclose(in_file);
        plugin->destroy(plugin);
        free_param_overrides(overrides, override_count);
        return fail("the plugin could not load its state");
    }

    clap_event_param_value_t param_events[max_param_overrides];
    bool valid_curves = load_automation(plugin);
    if (!valid_curves || !resolve_and_apply_params(plugin, overrides, override_count, param_events)) {
        fclose(in_file);
        plugin->destroy(plugin);
        free_param_overrides(overrides, override_count);
        return fail(valid_curves ? "could not resolve or validate -param override" :
                    "invalid automation: use an automatable parameter and values in range, with hold for switches");
    }

    const clap_plugin_audio_ports_t *audio_ports = plugin->get_extension(plugin, CLAP_EXT_AUDIO_PORTS);
    uint32_t input_count = audio_ports ? audio_ports->count(plugin, true) : 0;
    uint32_t output_count = audio_ports ? audio_ports->count(plugin, false) : 0;
    if (input_count == 0 || input_count > max_ports || output_count == 0 || output_count > max_ports) {
        fclose(in_file);
        plugin->destroy(plugin);
        free_param_overrides(overrides, override_count);
        return fail("effect requires 1 to 16 mono/stereo input and output ports");
    }

    clap_audio_buffer_t inputs[max_ports] = {0};
    clap_audio_buffer_t outputs[max_ports] = {0};
    float input_pcm[max_ports][2][block_size];
    float output_pcm[max_ports][2][block_size];
    float *input_channels[max_ports][2];
    float *output_channels[max_ports][2];
    uint32_t primary_input = 0, primary_output = 0;

    for (uint32_t i = 0; i < input_count; ++i) {
        clap_audio_port_info_t port = {0};
        if (!audio_ports->get(plugin, i, true, &port) || (port.channel_count != 1 && port.channel_count != 2)) {
            fclose(in_file);
            plugin->destroy(plugin);
            free_param_overrides(overrides, override_count);
            return fail("effect input ports must be mono or stereo");
        }
        if (port.flags & CLAP_AUDIO_PORT_IS_MAIN)
            primary_input = i;
        input_channels[i][0] = input_pcm[i][0];
        input_channels[i][1] = input_pcm[i][1];
        inputs[i] = (clap_audio_buffer_t){.data32 = input_channels[i], .channel_count = port.channel_count};
    }
    for (uint32_t i = 0; i < output_count; ++i) {
        clap_audio_port_info_t port = {0};
        if (!audio_ports->get(plugin, i, false, &port) || (port.channel_count != 1 && port.channel_count != 2)) {
            fclose(in_file);
            plugin->destroy(plugin);
            free_param_overrides(overrides, override_count);
            return fail("effect output ports must be mono or stereo");
        }
        if (port.flags & CLAP_AUDIO_PORT_IS_MAIN)
            primary_output = i;
        output_channels[i][0] = output_pcm[i][0];
        output_channels[i][1] = output_pcm[i][1];
        outputs[i] = (clap_audio_buffer_t){.data32 = output_channels[i], .channel_count = port.channel_count};
    }

    const clap_plugin_render_t *render = plugin->get_extension(plugin, CLAP_EXT_RENDER);
    if (render && (render->has_hard_realtime_requirement(plugin) || !render->set(plugin, CLAP_RENDER_OFFLINE))) {
        fclose(in_file);
        plugin->destroy(plugin);
        free_param_overrides(overrides, override_count);
        return fail("the plugin declined offline rendering");
    }
    if (!plugin->activate(plugin, rate, 1, block_size)) {
        fclose(in_file);
        plugin->destroy(plugin);
        free_param_overrides(overrides, override_count);
        return fail("the plugin could not start offline processing");
    }

    const clap_plugin_latency_t *latency_ext = plugin->get_extension(plugin, CLAP_EXT_LATENCY);
    uint32_t latency = latency_ext ? latency_ext->get(plugin) : 0;
    if (latency > rate * 30) {
        plugin->deactivate(plugin);
        plugin->destroy(plugin);
        fclose(in_file);
        free_param_overrides(overrides, override_count);
        return fail("plugin latency exceeds thirty seconds");
    }

    FILE *pcm = open_file(out_path, "wb");
    if (!pcm) {
        plugin->deactivate(plugin);
        plugin->destroy(plugin);
        fclose(in_file);
        free_param_overrides(overrides, override_count);
        return fail("cannot open effect PCM output");
    }

    thread_role = worker_audio;
    if (!plugin->start_processing(plugin)) {
        fclose(pcm);
        fclose(in_file);
        thread_role = worker_main;
        plugin->deactivate(plugin);
        plugin->destroy(plugin);
        free_param_overrides(overrides, override_count);
        return fail("the plugin could not start offline processing");
    }

    const uint64_t output_frames = input_frames + tail_frames;
    const uint64_t total_frames = output_frames + latency;
    float in_interleaved[block_size * 2];
    float out_interleaved[block_size * 2];
    const float *left = output_pcm[primary_output][0];
    const float *right = outputs[primary_output].channel_count == 1 ? left : output_pcm[primary_output][1];
    struct event_block block = {.param_events = param_events, .param_count = override_count};
    clap_input_events_t in_events = {.ctx = &block, .size = event_count, .get = event_at};
    clap_output_events_t out_events = {.try_push = discard_event};

    for (uint64_t frame = 0; frame < total_frames;) {
        uint64_t remaining = total_frames - frame;
        uint32_t size = remaining > block_size ? block_size : (uint32_t)remaining;
        clap_event_transport_t position;
        const clap_event_transport_t *transport = offline_transport(frame, rate, &size, &position);
        for (uint32_t port = 0; port < input_count; ++port) {
            memset(input_pcm[port], 0, sizeof(input_pcm[port]));
            inputs[port].constant_mask = (port == primary_input && frame < input_frames) ? 0 : ((1u << inputs[port].channel_count) - 1u);
        }
        if (frame < input_frames) {
            uint64_t avail = input_frames - frame;
            uint32_t to_read = avail > size ? size : (uint32_t)avail;
            if (fread(in_interleaved, sizeof(float) * 2, to_read, in_file) != to_read) {
                fclose(pcm);
                fclose(in_file);
                free_param_overrides(overrides, override_count);
                return fail("cannot read effect PCM input");
            }
            if (inputs[primary_input].channel_count == 1) {
                for (uint32_t i = 0; i < to_read; ++i)
                    input_pcm[primary_input][0][i] = 0.5f * (in_interleaved[i * 2] + in_interleaved[i * 2 + 1]);
            } else {
                for (uint32_t i = 0; i < to_read; ++i) {
                    input_pcm[primary_input][0][i] = in_interleaved[i * 2];
                    input_pcm[primary_input][1][i] = in_interleaved[i * 2 + 1];
                }
            }
        }
        for (uint32_t port = 0; port < output_count; ++port) {
            memset(output_pcm[port], 0, sizeof(output_pcm[port]));
            outputs[port].constant_mask = 0;
        }
        block.param_count = (frame == 0) ? override_count : 0;
        clap_process_t process = {
            .transport = transport, .steady_time = (int64_t)frame,
            .frames_count = size,
            .audio_inputs = inputs,
            .audio_inputs_count = input_count,
            .audio_outputs = outputs,
            .audio_outputs_count = output_count,
            .in_events = &in_events,
            .out_events = &out_events,
        };
        if (process_automated(plugin, &process, rate) == CLAP_PROCESS_ERROR || atomic_load(&host_state.restart_requested)) {
            fclose(pcm);
            fclose(in_file);
            free_param_overrides(overrides, override_count);
            return fail("plugin processing failed or requested an audio configuration restart");
        }
        if (atomic_exchange(&host_state.callback_requested, false)) {
            thread_role = worker_main;
            plugin->on_main_thread(plugin);
            thread_role = worker_audio;
        }
        uint32_t written = 0;
        for (uint32_t i = 0; i < size; ++i) {
            if (frame + i < latency)
                continue;
            float l = left[i];
            float r = right[i];
            if (!isfinite(l) || !isfinite(r)) {
                fclose(pcm);
                fclose(in_file);
                free_param_overrides(overrides, override_count);
                return fail("plugin produced a non-finite sample");
            }
            out_interleaved[written++] = l;
            out_interleaved[written++] = r;
        }
        if (written > 0 && fwrite(out_interleaved, sizeof(*out_interleaved), written, pcm) != written) {
            fclose(pcm);
            fclose(in_file);
            free_param_overrides(overrides, override_count);
            return fail("cannot write the frozen effect PCM");
        }
        frame += size;
    }

    fclose(in_file);
    if (fclose(pcm) != 0) {
        free_param_overrides(overrides, override_count);
        return fail("cannot finish the frozen effect PCM");
    }
    plugin->stop_processing(plugin);
    thread_role = worker_main;
    plugin->deactivate(plugin);
    if (state && state_out && state_out[0] && strcmp(state_out, "-") != 0) {
        if (!transfer_state(plugin, state, state_out, true)) {
            plugin->destroy(plugin);
            free_param_overrides(overrides, override_count);
            return fail("the plugin could not save its state");
        }
    }
    plugin->destroy(plugin);
    free_param_overrides(overrides, override_count);
    printf("{\"latency_frames\":%u,\"input_frames\":%llu,\"output_frames\":%llu,\"tail_frames\":%llu,\"params_applied\":%u}\n",
           latency, (unsigned long long)input_frames, (unsigned long long)output_frames, (unsigned long long)tail_frames, override_count);
    return 0;
}

/* ---------------- Persistent --stream mode ---------------- */

enum stream_opcode {
    STREAM_OP_OPEN        = 1,
    STREAM_OP_CONFIGURE   = 2,
    STREAM_OP_SET_PARAM   = 3,
    STREAM_OP_PUSH_EVENTS = 4,
    STREAM_OP_RENDER      = 5,
    STREAM_OP_SAVE_STATE  = 6,
    STREAM_OP_LOAD_STATE  = 7,
    STREAM_OP_GET_PARAMS  = 8,
    STREAM_OP_RESET       = 9,
    STREAM_OP_SHUTDOWN    = 10,
    STREAM_OP_AUTOMATION  = 11,
};

enum stream_event_kind {
    STREAM_EVENT_MIDI  = 1,
    STREAM_EVENT_PARAM = 2,
};

enum {
    stream_max_frames     = 4096,
    stream_max_payload    = 16 * 1024 * 1024,
    stream_max_events     = 4096,
    stream_wire_event_len = 24,
};

struct stream_event {
    uint32_t kind;
    uint32_t frame_offset;
    uint32_t id;
    uint8_t midi[4];
    double value;
    void *cookie;
};

struct stream_compiled_event {
    uint32_t time;
    uint32_t seq;
    union {
        clap_event_header_t header;
        clap_event_midi_t midi;
        clap_event_note_t note;
        clap_event_param_value_t param;
    } data;
};

struct stream_event_list {
    struct stream_compiled_event *items;
    uint32_t count;
};

static uint32_t CLAP_ABI stream_event_count(const clap_input_events_t *list) {
    const struct stream_event_list *ev = list->ctx;
    return ev->count;
}

static const clap_event_header_t *CLAP_ABI stream_event_at(const clap_input_events_t *list, uint32_t i) {
    const struct stream_event_list *ev = list->ctx;
    if (i >= ev->count)
        return NULL;
    return &ev->items[i].data.header;
}

static int compare_compiled_event(const void *a, const void *b) {
    const struct stream_compiled_event *ea = a;
    const struct stream_compiled_event *eb = b;
    if (ea->time < eb->time)
        return -1;
    if (ea->time > eb->time)
        return 1;
    if (ea->seq < eb->seq)
        return -1;
    if (ea->seq > eb->seq)
        return 1;
    return 0;
}

struct stream_mem_out {
    uint8_t *data;
    size_t len;
    size_t cap;
    bool overflow;
};

struct stream_mem_in {
    const uint8_t *data;
    size_t len;
    size_t pos;
};

static int64_t CLAP_ABI stream_mem_write(const clap_ostream_t *stream, const void *buffer, uint64_t size) {
    struct stream_mem_out *out = stream->ctx;
    if (size == 0)
        return 0;
    if (size > (uint64_t)(stream_max_payload - out->len)) {
        out->overflow = true;
        return -1;
    }
    size_t need = out->len + (size_t)size;
    if (need > out->cap) {
        size_t next = out->cap ? out->cap * 2 : 4096;
        while (next < need)
            next *= 2;
        if (next > stream_max_payload)
            next = need;
        uint8_t *grown = realloc(out->data, next);
        if (!grown) {
            out->overflow = true;
            return -1;
        }
        out->data = grown;
        out->cap = next;
    }
    memcpy(out->data + out->len, buffer, (size_t)size);
    out->len += (size_t)size;
    return (int64_t)size;
}

static int64_t CLAP_ABI stream_mem_read(const clap_istream_t *stream, void *buffer, uint64_t size) {
    struct stream_mem_in *in = stream->ctx;
    if (in->pos >= in->len)
        return 0;
    size_t avail = in->len - in->pos;
    size_t take = size < (uint64_t)avail ? (size_t)size : avail;
    memcpy(buffer, in->data + in->pos, take);
    in->pos += take;
    return (int64_t)take;
}

static uint32_t read_u32_le(const uint8_t *p) {
    return (uint32_t)p[0] | ((uint32_t)p[1] << 8) | ((uint32_t)p[2] << 16) | ((uint32_t)p[3] << 24);
}

static void write_u32_le(uint8_t *p, uint32_t v) {
    p[0] = (uint8_t)(v & 0xffu);
    p[1] = (uint8_t)((v >> 8) & 0xffu);
    p[2] = (uint8_t)((v >> 16) & 0xffu);
    p[3] = (uint8_t)((v >> 24) & 0xffu);
}

static void write_i32_le(uint8_t *p, int32_t v) {
    write_u32_le(p, (uint32_t)v);
}

static double read_f64_le(const uint8_t *p) {
    uint64_t bits = 0;
    for (int i = 0; i < 8; ++i)
        bits |= ((uint64_t)p[i]) << (8 * i);
    double v = 0.0;
    memcpy(&v, &bits, sizeof(v));
    return v;
}

static void write_f64_le(uint8_t *p, double v) {
    uint64_t bits = 0;
    memcpy(&bits, &v, sizeof(bits));
    for (int i = 0; i < 8; ++i)
        p[i] = (uint8_t)((bits >> (8 * i)) & 0xffu);
}

static float read_f32_le(const uint8_t *p) {
    uint32_t bits = read_u32_le(p);
    float v = 0.0f;
    memcpy(&v, &bits, sizeof(v));
    return v;
}

static void write_f32_le(uint8_t *p, float v) {
    uint32_t bits = 0;
    memcpy(&bits, &v, sizeof(bits));
    write_u32_le(p, bits);
}

#include "vst3.h"
#ifdef __APPLE__
#include "audio_unit.h"
#endif

static const clap_plugin_entry_t *open_entry(void *library, const char *path) {
#ifdef __APPLE__
    char *bundle = mac_bundle_path(path);
    if (bundle) path = bundle;
#endif
    const char *ext = strrchr(path, '.');
    const clap_plugin_entry_t *entry;
#ifdef __APPLE__
    if (ext && streq_ci(ext, ".component")) {
        entry = au_open(library, path);
    } else
#endif
    if (ext && (streq_ci(ext, ".vst3") || streq_ci(ext, ".so"))) {
        entry = vst_open(library, path);
    } else {
        entry = module_symbol(library, "clap_entry");
        if (!entry || !clap_version_is_compatible(entry->clap_version) || !entry->init(path))
            entry = NULL;
    }
#ifdef __APPLE__
    free(bundle);
#endif
    return entry;
}

static bool write_reply(uint32_t opcode, int32_t status, const void *payload, uint32_t len) {
    uint8_t hdr[12];
    write_u32_le(hdr, opcode);
    write_i32_le(hdr + 4, status);
    write_u32_le(hdr + 8, len);
    if (fwrite(hdr, 1, sizeof(hdr), stdout) != sizeof(hdr))
        return false;
    if (len > 0 && payload && fwrite(payload, 1, len, stdout) != len)
        return false;
    return fflush(stdout) == 0;
}

static bool write_error_reply(uint32_t opcode, int32_t status, const char *msg) {
    uint32_t len = msg ? (uint32_t)strlen(msg) : 0;
    return write_reply(opcode, status ? status : -1, msg, len);
}

struct stream_context {
    void *library;
    const clap_plugin_entry_t *entry;
    const clap_plugin_factory_t *factory;
    const clap_plugin_t *plugin;
    struct host_state host_state;
    clap_host_t host;
    bool active;
    bool processing;
    bool clap_notes;
    bool has_note_in;
    bool has_audio_in;
    bool has_state;
    bool has_params;
    uint32_t sample_rate;
    uint32_t max_frames;
    uint32_t latency;
    uint32_t input_count;
    uint32_t output_count;
    uint32_t primary_input;
    uint32_t primary_output;
    uint32_t primary_in_channels;
    uint32_t primary_out_channels;
    uint32_t param_count;
    clap_audio_buffer_t inputs[max_ports];
    clap_audio_buffer_t outputs[max_ports];
    float *input_channels[max_ports][2];
    float *output_channels[max_ports][2];
    float *pcm_pool; /* max_ports * 2 * stream_max_frames * 2 (in + out) */
    uint64_t steady_time;
    struct stream_event *pending;
    uint32_t pending_count;
    struct stream_compiled_event *compiled;
    uint8_t *reply_buf;
    size_t reply_cap;
};

static void stream_close_plugin(struct stream_context *sc) {
    automation.count = 0;
    if (sc->plugin) {
        if (sc->processing) {
            thread_role = worker_audio;
            sc->plugin->stop_processing(sc->plugin);
            sc->processing = false;
        }
        thread_role = worker_main;
        if (sc->active) {
            sc->plugin->deactivate(sc->plugin);
            sc->active = false;
        }
        sc->plugin->destroy(sc->plugin);
        sc->plugin = NULL;
    }
    if (sc->entry) {
        sc->entry->deinit();
        sc->entry = NULL;
    }
    if (sc->library) {
        close_module(sc->library);
        sc->library = NULL;
    }
    sc->factory = NULL;
    sc->clap_notes = false;
    sc->has_note_in = false;
    sc->has_audio_in = false;
    sc->has_state = false;
    sc->has_params = false;
    sc->input_count = 0;
    sc->output_count = 0;
    sc->primary_input = 0;
    sc->primary_output = 0;
    sc->primary_in_channels = 0;
    sc->primary_out_channels = 0;
    sc->param_count = 0;
    sc->latency = 0;
    sc->steady_time = 0;
    sc->pending_count = 0;
    memset(&sc->host_state, 0, sizeof(sc->host_state));
}

static bool stream_resolve_param(const clap_plugin_t *plugin, uint32_t param_id, double value, clap_param_info_t *out_info) {
    if (!isfinite(value))
        return false;
    const clap_plugin_params_t *params = plugin->get_extension(plugin, CLAP_EXT_PARAMS);
    if (!params || !params->count || !params->get_info)
        return false;
    uint32_t count = params->count(plugin);
    if (count > 4096)
        count = 4096;
    for (uint32_t i = 0; i < count; ++i) {
        clap_param_info_t info = {0};
        if (!params->get_info(plugin, i, &info))
            continue;
        if (info.id == (clap_id)param_id) {
            if ((info.flags & CLAP_PARAM_IS_READONLY) || value < info.min_value || value > info.max_value)
                return false;
            *out_info = info;
            return true;
        }
    }
    return false;
}

static bool stream_queue_event(struct stream_context *sc, const struct stream_event *ev) {
    if (sc->pending_count >= stream_max_events)
        return false;
    sc->pending[sc->pending_count++] = *ev;
    return true;
}

static bool stream_handle_open(struct stream_context *sc, const uint8_t *req, uint32_t req_len) {
    if (req_len < 8)
        return write_error_reply(STREAM_OP_OPEN, -1, "open request too short");
    uint32_t path_len = read_u32_le(req);
    if (path_len == 0 || path_len > 4096 || 8 + path_len > req_len)
        return write_error_reply(STREAM_OP_OPEN, -1, "invalid plugin path length");
    uint32_t id_len = read_u32_le(req + 4 + path_len);
    if (id_len > 1024 || 8 + path_len + id_len != req_len)
        return write_error_reply(STREAM_OP_OPEN, -1, "invalid plugin ID length");

    char *plugin_path = malloc(path_len + 1);
    char *plugin_id = malloc(id_len + 1);
    if (!plugin_path || !plugin_id) {
        free(plugin_path);
        free(plugin_id);
        return write_error_reply(STREAM_OP_OPEN, -1, "out of memory");
    }
    memcpy(plugin_path, req + 4, path_len);
    plugin_path[path_len] = '\0';
    if (id_len > 0)
        memcpy(plugin_id, req + 8 + path_len, id_len);
    plugin_id[id_len] = '\0';

    stream_close_plugin(sc);
    thread_role = worker_main;

    sc->library = open_module(plugin_path);
    if (!sc->library) {
        const char *err = module_error();
        free(plugin_path);
        free(plugin_id);
        return write_error_reply(STREAM_OP_OPEN, -1, err ? err : "dlopen failed");
    }
    sc->entry = open_entry(sc->library, plugin_path);
    if (!sc->entry) {
        free(plugin_path);
        free(plugin_id);
        stream_close_plugin(sc);
        return write_error_reply(STREAM_OP_OPEN, -1, "no compatible plugin entry");
    }
    sc->factory = sc->entry->get_factory(CLAP_PLUGIN_FACTORY_ID);
    if (!sc->factory) {
        free(plugin_path);
        free(plugin_id);
        stream_close_plugin(sc);
        return write_error_reply(STREAM_OP_OPEN, -1, "the file exposes no compatible plugins");
    }

    const char *chosen_id = plugin_id;
    if (id_len == 0) {
        uint32_t count = sc->factory->get_plugin_count(sc->factory);
        if (count == 0) {
            free(plugin_path);
            free(plugin_id);
            stream_close_plugin(sc);
            return write_error_reply(STREAM_OP_OPEN, -1, "CLAP factory exposes no plugins");
        }
        const clap_plugin_descriptor_t *desc = sc->factory->get_plugin_descriptor(sc->factory, 0);
        if (!desc || !desc->id || !desc->id[0]) {
            free(plugin_path);
            free(plugin_id);
            stream_close_plugin(sc);
            return write_error_reply(STREAM_OP_OPEN, -1, "missing plugin descriptor ID");
        }
        if (count > 1) {
            free(plugin_path);
            free(plugin_id);
            stream_close_plugin(sc);
            return write_error_reply(STREAM_OP_OPEN, -1, "multiple plugins in file; specify plugin_id");
        }
        chosen_id = desc->id;
    }

    sc->host = make_host(&sc->host_state);
    sc->plugin = sc->factory->create_plugin(sc->factory, &sc->host, chosen_id);
    if (!sc->plugin || !sc->plugin->init(sc->plugin)) {
        free(plugin_path);
        free(plugin_id);
        sc->plugin = NULL;
        stream_close_plugin(sc);
        return write_error_reply(STREAM_OP_OPEN, -1, "could not initialize plugin");
    }

    const clap_plugin_audio_ports_t *audio_ports = sc->plugin->get_extension(sc->plugin, CLAP_EXT_AUDIO_PORTS);
    const clap_plugin_note_ports_t *note_ports = sc->plugin->get_extension(sc->plugin, CLAP_EXT_NOTE_PORTS);
    const clap_plugin_params_t *params = sc->plugin->get_extension(sc->plugin, CLAP_EXT_PARAMS);
    const clap_plugin_state_t *state_ext = sc->plugin->get_extension(sc->plugin, CLAP_EXT_STATE);

    sc->has_state = state_ext != NULL;
    sc->has_params = params != NULL;
    sc->param_count = (params && params->count) ? params->count(sc->plugin) : 0;

    if (note_ports && note_ports->count && note_ports->count(sc->plugin, true) > 0 && note_ports->get) {
        clap_note_port_info_t note_info = {0};
        if (note_ports->get(sc->plugin, 0, true, &note_info)) {
            if (note_info.supported_dialects & (CLAP_NOTE_DIALECT_CLAP | CLAP_NOTE_DIALECT_MIDI | CLAP_NOTE_DIALECT_MIDI_MPE)) {
                sc->has_note_in = true;
                sc->clap_notes = (note_info.supported_dialects & CLAP_NOTE_DIALECT_CLAP) &&
                    (note_info.preferred_dialect == CLAP_NOTE_DIALECT_CLAP ||
                     !(note_info.supported_dialects & (CLAP_NOTE_DIALECT_MIDI | CLAP_NOTE_DIALECT_MIDI_MPE)));
            }
        }
    }

    sc->input_count = audio_ports ? audio_ports->count(sc->plugin, true) : 0;
    sc->output_count = audio_ports ? audio_ports->count(sc->plugin, false) : 0;
    if (sc->output_count == 0 || sc->output_count > max_ports || sc->input_count > max_ports) {
        free(plugin_path);
        free(plugin_id);
        stream_close_plugin(sc);
        return write_error_reply(STREAM_OP_OPEN, -1, "plugin audio port layout unsupported");
    }

    for (uint32_t i = 0; i < sc->input_count; ++i) {
        clap_audio_port_info_t port = {0};
        if (!audio_ports->get(sc->plugin, i, true, &port) || (port.channel_count != 1 && port.channel_count != 2)) {
            free(plugin_path);
            free(plugin_id);
            stream_close_plugin(sc);
            return write_error_reply(STREAM_OP_OPEN, -1, "plugin input ports must be mono or stereo");
        }
        if ((port.flags & CLAP_AUDIO_PORT_IS_MAIN) || i == 0) {
            sc->primary_input = i;
            sc->primary_in_channels = port.channel_count;
        }
        sc->input_channels[i][0] = sc->pcm_pool + (i * 2 + 0) * stream_max_frames;
        sc->input_channels[i][1] = sc->pcm_pool + (i * 2 + 1) * stream_max_frames;
        sc->inputs[i] = (clap_audio_buffer_t){.data32 = sc->input_channels[i], .channel_count = port.channel_count};
    }
    sc->has_audio_in = sc->input_count > 0;

    for (uint32_t i = 0; i < sc->output_count; ++i) {
        clap_audio_port_info_t port = {0};
        if (!audio_ports->get(sc->plugin, i, false, &port) || (port.channel_count != 1 && port.channel_count != 2)) {
            free(plugin_path);
            free(plugin_id);
            stream_close_plugin(sc);
            return write_error_reply(STREAM_OP_OPEN, -1, "plugin output ports must be mono or stereo");
        }
        if ((port.flags & CLAP_AUDIO_PORT_IS_MAIN) || i == 0) {
            sc->primary_output = i;
            sc->primary_out_channels = port.channel_count;
        }
        size_t base = (size_t)max_ports * 2 * stream_max_frames;
        sc->output_channels[i][0] = sc->pcm_pool + base + (i * 2 + 0) * stream_max_frames;
        sc->output_channels[i][1] = sc->pcm_pool + base + (i * 2 + 1) * stream_max_frames;
        sc->outputs[i] = (clap_audio_buffer_t){.data32 = sc->output_channels[i], .channel_count = port.channel_count};
    }

    uint32_t flags = 0;
    if (sc->has_note_in) flags |= 1u << 0;
    if (sc->has_audio_in) flags |= 1u << 1;
    if (sc->has_state) flags |= 1u << 2;
    if (sc->has_params) flags |= 1u << 3;
    if (sc->clap_notes) flags |= 1u << 4;

    uint32_t actual_id_len = (uint32_t)strlen(chosen_id);
    uint32_t rep_len = 20 + actual_id_len;
    uint8_t *rep = malloc(rep_len);
    if (!rep) {
        free(plugin_path);
        free(plugin_id);
        stream_close_plugin(sc);
        return write_error_reply(STREAM_OP_OPEN, -1, "out of memory");
    }
    write_u32_le(rep + 0, flags);
    write_u32_le(rep + 4, sc->primary_in_channels);
    write_u32_le(rep + 8, sc->primary_out_channels);
    write_u32_le(rep + 12, sc->param_count);
    write_u32_le(rep + 16, actual_id_len);
    if (actual_id_len > 0)
        memcpy(rep + 20, chosen_id, actual_id_len);

    bool ok = write_reply(STREAM_OP_OPEN, 0, rep, rep_len);
    free(rep);
    free(plugin_path);
    free(plugin_id);
    return ok;
}

static bool stream_handle_configure(struct stream_context *sc, const uint8_t *req, uint32_t req_len) {
    if (!sc->plugin)
        return write_error_reply(STREAM_OP_CONFIGURE, -1, "no plugin is open");
    if (req_len != 12)
        return write_error_reply(STREAM_OP_CONFIGURE, -1, "configure expects 12 bytes");
    uint32_t sample_rate = read_u32_le(req + 0);
    uint32_t max_frames = read_u32_le(req + 4);
    uint32_t flags = read_u32_le(req + 8);
    if (sample_rate < 8000 || sample_rate > 192000)
        return write_error_reply(STREAM_OP_CONFIGURE, -1, "invalid sample rate");
    if (max_frames == 0 || max_frames > stream_max_frames)
        return write_error_reply(STREAM_OP_CONFIGURE, -1, "invalid max_frames");

    if (sc->processing) {
        thread_role = worker_audio;
        sc->plugin->stop_processing(sc->plugin);
        sc->processing = false;
    }
    thread_role = worker_main;
    if (sc->active) {
        sc->plugin->deactivate(sc->plugin);
        sc->active = false;
    }

    bool offline = (flags & 1u) != 0;
    const clap_plugin_render_t *render = sc->plugin->get_extension(sc->plugin, CLAP_EXT_RENDER);
    if (render && render->set) {
        if (offline && render->has_hard_realtime_requirement && render->has_hard_realtime_requirement(sc->plugin))
            return write_error_reply(STREAM_OP_CONFIGURE, -1, "plugin requires realtime rendering");
        if (!render->set(sc->plugin, offline ? CLAP_RENDER_OFFLINE : CLAP_RENDER_REALTIME))
            return write_error_reply(STREAM_OP_CONFIGURE, -1, "plugin rejected render mode");
    }
    if (!sc->plugin->activate(sc->plugin, (double)sample_rate, 1, max_frames))
        return write_error_reply(STREAM_OP_CONFIGURE, -1, "plugin activation failed");
    sc->active = true;
    sc->sample_rate = sample_rate;
    sc->max_frames = max_frames;

    const clap_plugin_latency_t *latency_ext = sc->plugin->get_extension(sc->plugin, CLAP_EXT_LATENCY);
    sc->latency = latency_ext ? latency_ext->get(sc->plugin) : 0;

    thread_role = worker_audio;
    if (!sc->plugin->start_processing(sc->plugin)) {
        thread_role = worker_main;
        sc->plugin->deactivate(sc->plugin);
        sc->active = false;
        return write_error_reply(STREAM_OP_CONFIGURE, -1, "plugin start_processing failed");
    }
    sc->processing = true;
    thread_role = worker_main;
    sc->steady_time = 0;

    uint8_t rep[12];
    write_u32_le(rep + 0, sc->latency);
    write_u32_le(rep + 4, sc->primary_in_channels);
    write_u32_le(rep + 8, sc->primary_out_channels);
    return write_reply(STREAM_OP_CONFIGURE, 0, rep, sizeof(rep));
}

static bool stream_handle_set_param(struct stream_context *sc, const uint8_t *req, uint32_t req_len) {
    if (!sc->plugin)
        return write_error_reply(STREAM_OP_SET_PARAM, -1, "no plugin is open");
    if (req_len < 4)
        return write_error_reply(STREAM_OP_SET_PARAM, -1, "set_param request too short");
    uint32_t count = read_u32_le(req);
    if (count > max_param_overrides || 4 + count * 12 != req_len)
        return write_error_reply(STREAM_OP_SET_PARAM, -1, "invalid set_param payload");

    thread_role = worker_main;
    clap_event_param_value_t flush_events[max_param_overrides];
    for (uint32_t i = 0; i < count; ++i) {
        const uint8_t *entry = req + 4 + i * 12;
        uint32_t pid = read_u32_le(entry);
        double val = read_f64_le(entry + 4);
        clap_param_info_t info = {0};
        if (!stream_resolve_param(sc->plugin, pid, val, &info))
            return write_error_reply(STREAM_OP_SET_PARAM, -1, "unknown or out-of-range parameter");
#ifdef __APPLE__
        // AU setters can run between renders. Capture a manual change even
        // when the user saves a preset before starting playback.
        if (sc->processing && sc->entry == &au_entry) {
            if (AudioUnitSetParameter(au(sc->plugin)->unit, pid, kAudioUnitScope_Global, 0, (Float32)val, 0))
                return write_error_reply(STREAM_OP_SET_PARAM, -1, "the Audio Unit rejected this value");
            continue;
        }
#endif
        if (sc->processing) {
            struct stream_event ev = {
                .kind = STREAM_EVENT_PARAM,
                .frame_offset = 0,
                .id = pid,
                .value = val,
                .cookie = info.cookie,
            };
            if (!stream_queue_event(sc, &ev))
                return write_error_reply(STREAM_OP_SET_PARAM, -1, "event queue full");
        } else {
            flush_events[i] = (clap_event_param_value_t){
                .header = {
                    .size = sizeof(clap_event_param_value_t),
                    .time = 0,
                    .space_id = CLAP_CORE_EVENT_SPACE_ID,
                    .type = CLAP_EVENT_PARAM_VALUE,
                    .flags = 0,
                },
                .param_id = info.id,
                .cookie = info.cookie,
                .note_id = -1,
                .port_index = -1,
                .channel = -1,
                .key = -1,
                .value = val,
            };
        }
    }
    if (!sc->processing && count > 0) {
        const clap_plugin_params_t *params = sc->plugin->get_extension(sc->plugin, CLAP_EXT_PARAMS);
        if (params && params->flush) {
            struct event_block flush_block = {.param_events = flush_events, .param_count = count};
            clap_input_events_t in = {.ctx = &flush_block, .size = param_only_count, .get = param_only_at};
            clap_output_events_t out = {.try_push = discard_event};
            params->flush(sc->plugin, &in, &out);
        }
    }
    return write_reply(STREAM_OP_SET_PARAM, 0, NULL, 0);
}

static bool stream_handle_push_events(struct stream_context *sc, const uint8_t *req, uint32_t req_len) {
    if (!sc->plugin)
        return write_error_reply(STREAM_OP_PUSH_EVENTS, -1, "no plugin is open");
    if (req_len < 4)
        return write_error_reply(STREAM_OP_PUSH_EVENTS, -1, "push_events request too short");
    uint32_t count = read_u32_le(req);
    if (count > stream_max_events || 4 + count * stream_wire_event_len != req_len)
        return write_error_reply(STREAM_OP_PUSH_EVENTS, -1, "invalid push_events payload");

    thread_role = worker_main;
    for (uint32_t i = 0; i < count; ++i) {
        const uint8_t *p = req + 4 + i * stream_wire_event_len;
        struct stream_event ev = {
            .kind = read_u32_le(p + 0),
            .frame_offset = read_u32_le(p + 4),
            .id = read_u32_le(p + 8),
            .midi = {p[12], p[13], p[14], p[15]},
            .value = read_f64_le(p + 16),
        };
        if (ev.kind == STREAM_EVENT_PARAM) {
            clap_param_info_t info = {0};
            if (!stream_resolve_param(sc->plugin, ev.id, ev.value, &info))
                return write_error_reply(STREAM_OP_PUSH_EVENTS, -1, "unknown or out-of-range parameter");
            ev.cookie = info.cookie;
        } else if (ev.kind != STREAM_EVENT_MIDI) {
            return write_error_reply(STREAM_OP_PUSH_EVENTS, -1, "unknown event kind");
        }
        if (!stream_queue_event(sc, &ev))
            return write_error_reply(STREAM_OP_PUSH_EVENTS, -1, "event queue full");
    }
    return write_reply(STREAM_OP_PUSH_EVENTS, 0, NULL, 0);
}

static bool stream_handle_render(struct stream_context *sc, const uint8_t *req, uint32_t req_len) {
    if (!sc->plugin || !sc->processing)
        return write_error_reply(STREAM_OP_RENDER, -1, "plugin is not configured for streaming");
    if (req_len < 12)
        return write_error_reply(STREAM_OP_RENDER, -1, "render request too short");
    uint32_t frames = read_u32_le(req + 0);
    uint32_t flags = read_u32_le(req + 4);
    uint32_t inline_count = read_u32_le(req + 8);
    if (frames == 0 || frames > sc->max_frames)
        return write_error_reply(STREAM_OP_RENDER, -1, "invalid render frame count");
    if (inline_count > stream_max_events)
        return write_error_reply(STREAM_OP_RENDER, -1, "too many inline events");
    bool has_input_audio = (flags & 1u) != 0;
    size_t expected = 12 + (size_t)inline_count * stream_wire_event_len + (has_input_audio ? (size_t)frames * 8 : 0);
    bool timed = (flags & 2u) != 0;
    if (expected + (timed ? transport_bytes : 0) != req_len)
        return write_error_reply(STREAM_OP_RENDER, -1, "render payload length mismatch");

    clap_event_transport_t position;
    if (timed) {
        const uint8_t *row = req + expected;
        if (!valid_marker(row)) return write_error_reply(STREAM_OP_RENDER, -1, "invalid plugin transport");
        decode_transport(row, marker_frame(row), sc->sample_rate, &position);
    }
    uint32_t total_events = sc->pending_count;
    if (total_events + inline_count > stream_max_events) {
        sc->pending_count = 0;
        return write_error_reply(STREAM_OP_RENDER, -1, "combined event count exceeds limit");
    }

    uint32_t compiled_count = 0;
    uint32_t seq = 0;
    const uint32_t pending_n = sc->pending_count;
    sc->pending_count = 0;

    for (uint32_t i = 0; i < pending_n + inline_count; ++i) {
        struct stream_event ev;
        if (i < pending_n) {
            ev = sc->pending[i];
        } else {
            const uint8_t *p = req + 12 + (size_t)(i - pending_n) * stream_wire_event_len;
            ev = (struct stream_event){
                .kind = read_u32_le(p + 0),
                .frame_offset = read_u32_le(p + 4),
                .id = read_u32_le(p + 8),
                .midi = {p[12], p[13], p[14], p[15]},
                .value = read_f64_le(p + 16),
                .cookie = NULL,
            };
            if (ev.kind == STREAM_EVENT_PARAM) {
                clap_param_info_t info = {0};
                thread_role = worker_main;
                if (!stream_resolve_param(sc->plugin, ev.id, ev.value, &info))
                    return write_error_reply(STREAM_OP_RENDER, -1, "unknown or out-of-range parameter");
                ev.cookie = info.cookie;
            } else if (ev.kind != STREAM_EVENT_MIDI) {
                return write_error_reply(STREAM_OP_RENDER, -1, "unknown event kind");
            }
        }
        uint32_t t = ev.frame_offset < frames ? ev.frame_offset : (frames - 1);
        struct stream_compiled_event *dst = &sc->compiled[compiled_count];
        memset(dst, 0, sizeof(*dst));
        dst->time = t;
        dst->seq = seq++;
        if (ev.kind == STREAM_EVENT_PARAM) {
            dst->data.param = (clap_event_param_value_t){
                .header = {
                    .size = sizeof(clap_event_param_value_t),
                    .time = t,
                    .space_id = CLAP_CORE_EVENT_SPACE_ID,
                    .type = CLAP_EVENT_PARAM_VALUE,
                    .flags = 0,
                },
                .param_id = (clap_id)ev.id,
                .cookie = ev.cookie,
                .note_id = -1,
                .port_index = -1,
                .channel = -1,
                .key = -1,
                .value = ev.value,
            };
            compiled_count++;
        } else {
            uint8_t status = ev.midi[0] & 0xf0u;
            if (sc->clap_notes && (status == 0x90u || status == 0x80u)) {
                bool is_on = (status == 0x90u && ev.midi[2] > 0);
                int32_t note_id = ev.id > 0 ? (int32_t)ev.id : (int32_t)(ev.midi[1] + 1);
                dst->data.note = (clap_event_note_t){
                    .header = {
                        .size = sizeof(clap_event_note_t),
                        .time = t,
                        .space_id = CLAP_CORE_EVENT_SPACE_ID,
                        .type = is_on ? CLAP_EVENT_NOTE_ON : CLAP_EVENT_NOTE_OFF,
                        .flags = 0,
                    },
                    .note_id = note_id,
                    .port_index = 0,
                    .channel = (int16_t)(ev.midi[0] & 0x0fu),
                    .key = (int16_t)ev.midi[1],
                    .velocity = is_on ? (ev.midi[2] / 127.0) : 0.0,
                };
            } else {
                dst->data.midi = (clap_event_midi_t){
                    .header = {
                        .size = sizeof(clap_event_midi_t),
                        .time = t,
                        .space_id = CLAP_CORE_EVENT_SPACE_ID,
                        .type = CLAP_EVENT_MIDI,
                        .flags = 0,
                    },
                    .port_index = 0,
                    .data = {ev.midi[0], ev.midi[1], ev.midi[2]},
                };
            }
            compiled_count++;
        }
    }
    if (compiled_count > 1)
        qsort(sc->compiled, compiled_count, sizeof(sc->compiled[0]), compare_compiled_event);

    for (uint32_t port = 0; port < sc->input_count; ++port) {
        memset(sc->input_channels[port][0], 0, sizeof(float) * frames);
        memset(sc->input_channels[port][1], 0, sizeof(float) * frames);
        sc->inputs[port].constant_mask = (port == sc->primary_input && has_input_audio)
            ? 0
            : ((1u << sc->inputs[port].channel_count) - 1u);
    }
    if (has_input_audio && sc->input_count > 0) {
        const uint8_t *pcm_in = req + 12 + (size_t)inline_count * stream_wire_event_len;
        if (sc->inputs[sc->primary_input].channel_count == 1) {
            for (uint32_t i = 0; i < frames; ++i) {
                float l = read_f32_le(pcm_in + i * 8);
                float r = read_f32_le(pcm_in + i * 8 + 4);
                sc->input_channels[sc->primary_input][0][i] = 0.5f * (l + r);
            }
        } else {
            for (uint32_t i = 0; i < frames; ++i) {
                sc->input_channels[sc->primary_input][0][i] = read_f32_le(pcm_in + i * 8);
                sc->input_channels[sc->primary_input][1][i] = read_f32_le(pcm_in + i * 8 + 4);
            }
        }
    }
    for (uint32_t port = 0; port < sc->output_count; ++port) {
        memset(sc->output_channels[port][0], 0, sizeof(float) * frames);
        memset(sc->output_channels[port][1], 0, sizeof(float) * frames);
        sc->outputs[port].constant_mask = 0;
    }

    struct stream_event_list ev_list = {.items = sc->compiled, .count = compiled_count};
    clap_input_events_t in_events = {.ctx = &ev_list, .size = stream_event_count, .get = stream_event_at};
    clap_output_events_t out_events = {.try_push = discard_event};

    clap_process_t process = {
        .transport = timed ? &position : NULL,
        .steady_time = (int64_t)sc->steady_time,
        .frames_count = frames,
        .audio_inputs = sc->input_count ? sc->inputs : NULL,
        .audio_inputs_count = sc->input_count,
        .audio_outputs = sc->outputs,
        .audio_outputs_count = sc->output_count,
        .in_events = &in_events,
        .out_events = &out_events,
    };

    thread_role = worker_audio;
    clap_process_status pstatus = process_automated(sc->plugin, &process, sc->sample_rate);
    if (atomic_exchange(&sc->host_state.callback_requested, false)) {
        thread_role = worker_main;
        sc->plugin->on_main_thread(sc->plugin);
    }
    thread_role = worker_main;
    if (pstatus == CLAP_PROCESS_ERROR || atomic_load(&sc->host_state.restart_requested))
        return write_error_reply(STREAM_OP_RENDER, -1, "plugin processing failed or requested restart");

    size_t out_bytes = (size_t)frames * 8;
    if (out_bytes > sc->reply_cap) {
        uint8_t *grown = realloc(sc->reply_buf, out_bytes);
        if (!grown)
            return write_error_reply(STREAM_OP_RENDER, -1, "out of memory");
        sc->reply_buf = grown;
        sc->reply_cap = out_bytes;
    }

    const float *left = sc->output_channels[sc->primary_output][0];
    const float *right = sc->outputs[sc->primary_output].channel_count == 1 ? left : sc->output_channels[sc->primary_output][1];
    for (uint32_t i = 0; i < frames; ++i) {
        float l = left[i];
        float r = right[i];
        if (!isfinite(l) || !isfinite(r))
            return write_error_reply(STREAM_OP_RENDER, -1, "plugin produced non-finite sample");
        write_f32_le(sc->reply_buf + i * 8, l);
        write_f32_le(sc->reply_buf + i * 8 + 4, r);
    }
    sc->steady_time += frames;
    return write_reply(STREAM_OP_RENDER, 0, sc->reply_buf, (uint32_t)out_bytes);
}

static bool stream_handle_save_state(struct stream_context *sc) {
    if (!sc->plugin)
        return write_error_reply(STREAM_OP_SAVE_STATE, -1, "no plugin is open");
    const clap_plugin_state_t *state = sc->plugin->get_extension(sc->plugin, CLAP_EXT_STATE);
    if (!state || !state->save)
        return write_error_reply(STREAM_OP_SAVE_STATE, -1, "plugin does not support state");
    thread_role = worker_main;
    struct stream_mem_out buf = {0};
    clap_ostream_t stream = {.ctx = &buf, .write = stream_mem_write};
    bool ok = state->save(sc->plugin, &stream) && !buf.overflow;
    if (!ok) {
        free(buf.data);
        return write_error_reply(STREAM_OP_SAVE_STATE, -1, "plugin failed to save state");
    }
    bool sent = write_reply(STREAM_OP_SAVE_STATE, 0, buf.data, (uint32_t)buf.len);
    free(buf.data);
    return sent;
}

static bool stream_handle_load_state(struct stream_context *sc, const uint8_t *req, uint32_t req_len) {
    if (!sc->plugin)
        return write_error_reply(STREAM_OP_LOAD_STATE, -1, "no plugin is open");
    const clap_plugin_state_t *state = sc->plugin->get_extension(sc->plugin, CLAP_EXT_STATE);
    if (!state || !state->load)
        return write_error_reply(STREAM_OP_LOAD_STATE, -1, "plugin does not support state");
    thread_role = worker_main;
    struct stream_mem_in buf = {.data = req, .len = req_len, .pos = 0};
    clap_istream_t stream = {.ctx = &buf, .read = stream_mem_read};
    if (!state->load(sc->plugin, &stream))
        return write_error_reply(STREAM_OP_LOAD_STATE, -1, "plugin failed to load state");
    return write_reply(STREAM_OP_LOAD_STATE, 0, NULL, 0);
}

static bool stream_handle_get_params(struct stream_context *sc) {
    if (!sc->plugin)
        return write_error_reply(STREAM_OP_GET_PARAMS, -1, "no plugin is open");
    thread_role = worker_main;
    const clap_plugin_params_t *params = sc->plugin->get_extension(sc->plugin, CLAP_EXT_PARAMS);
    if (!params || !params->count || !params->get_info) {
        uint8_t zero[4] = {0};
        return write_reply(STREAM_OP_GET_PARAMS, 0, zero, 4);
    }
    uint32_t count = params->count(sc->plugin);
    if (count > 4096)
        count = 4096;
    size_t need = 4 + (size_t)count * 12;
    if (need > sc->reply_cap) {
        uint8_t *grown = realloc(sc->reply_buf, need);
        if (!grown)
            return write_error_reply(STREAM_OP_GET_PARAMS, -1, "out of memory");
        sc->reply_buf = grown;
        sc->reply_cap = need;
    }
    uint32_t actual = 0;
    for (uint32_t i = 0; i < count; ++i) {
        clap_param_info_t info = {0};
        if (!params->get_info(sc->plugin, i, &info))
            continue;
        double val = info.default_value;
        if (params->get_value)
            (void)params->get_value(sc->plugin, info.id, &val);
        for (uint32_t j = 0; j < sc->pending_count; ++j) {
            if (sc->pending[j].kind == STREAM_EVENT_PARAM && sc->pending[j].id == (uint32_t)info.id)
                val = sc->pending[j].value;
        }
        uint8_t *dst = sc->reply_buf + 4 + (size_t)actual * 12;
        write_u32_le(dst, (uint32_t)info.id);
        write_f64_le(dst + 4, val);
        actual++;
    }
    write_u32_le(sc->reply_buf, actual);
    return write_reply(STREAM_OP_GET_PARAMS, 0, sc->reply_buf, 4 + actual * 12);
}

static bool stream_handle_reset(struct stream_context *sc) {
    if (!sc->plugin)
        return write_error_reply(STREAM_OP_RESET, -1, "no plugin is open");
    if (sc->plugin->reset) {
        thread_role = worker_audio;
        sc->plugin->reset(sc->plugin);
        thread_role = worker_main;
    }
    sc->pending_count = 0;
    sc->steady_time = 0;
    return write_reply(STREAM_OP_RESET, 0, NULL, 0);
}

static int run_stream_loop(void) {
    struct stream_context sc = {0};
    sc.pcm_pool = calloc((size_t)max_ports * 2 * stream_max_frames * 2, sizeof(float));
    sc.pending = calloc(stream_max_events, sizeof(*sc.pending));
    sc.compiled = calloc(stream_max_events, sizeof(*sc.compiled));
    sc.reply_cap = (size_t)stream_max_frames * 8;
    sc.reply_buf = malloc(sc.reply_cap);
    if (!sc.pcm_pool || !sc.pending || !sc.compiled || !sc.reply_buf) {
        free(sc.pcm_pool);
        free(sc.pending);
        free(sc.compiled);
        free(sc.reply_buf);
        return fail("out of memory initializing stream worker");
    }

    uint8_t *req_buf = NULL;
    size_t req_cap = 0;
    int exit_code = 0;

    for (;;) {
        uint8_t hdr[8];
        size_t n = fread(hdr, 1, sizeof(hdr), stdin);
        if (n == 0) {
            /* Clean EOF when parent closes stdin. */
            break;
        }
        if (n != sizeof(hdr)) {
            exit_code = 1;
            break;
        }
        uint32_t opcode = read_u32_le(hdr + 0);
        uint32_t payload_len = read_u32_le(hdr + 4);
        if (payload_len > stream_max_payload) {
            (void)write_error_reply(opcode, -1, "request payload exceeds limit");
            exit_code = 1;
            break;
        }
        if (payload_len > req_cap) {
            uint8_t *grown = realloc(req_buf, payload_len);
            if (!grown) {
                (void)write_error_reply(opcode, -1, "out of memory");
                exit_code = 1;
                break;
            }
            req_buf = grown;
            req_cap = payload_len;
        }
        if (payload_len > 0 && fread(req_buf, 1, payload_len, stdin) != payload_len) {
            exit_code = 1;
            break;
        }

        if (opcode == STREAM_OP_SHUTDOWN) {
            stream_close_plugin(&sc);
            (void)write_reply(STREAM_OP_SHUTDOWN, 0, NULL, 0);
            break;
        }

        bool cont = true;
        switch (opcode) {
        case STREAM_OP_OPEN:
            cont = stream_handle_open(&sc, req_buf, payload_len);
            break;
        case STREAM_OP_CONFIGURE:
            cont = stream_handle_configure(&sc, req_buf, payload_len);
            break;
        case STREAM_OP_AUTOMATION:
            thread_role = worker_main;
            cont = read_automation(sc.plugin, req_buf, payload_len) ? write_reply(opcode, 0, NULL, 0) :
                write_error_reply(opcode, -1, "invalid automation: use an automatable parameter and values in range, with hold for switches");
            break;
        case STREAM_OP_SET_PARAM:
            cont = stream_handle_set_param(&sc, req_buf, payload_len);
            break;
        case STREAM_OP_PUSH_EVENTS:
            cont = stream_handle_push_events(&sc, req_buf, payload_len);
            break;
        case STREAM_OP_RENDER:
            cont = stream_handle_render(&sc, req_buf, payload_len);
            break;
        case STREAM_OP_SAVE_STATE:
            cont = stream_handle_save_state(&sc);
            break;
        case STREAM_OP_LOAD_STATE:
            cont = stream_handle_load_state(&sc, req_buf, payload_len);
            break;
        case STREAM_OP_GET_PARAMS:
            cont = stream_handle_get_params(&sc);
            break;
        case STREAM_OP_RESET:
            cont = stream_handle_reset(&sc);
            break;
        default:
            cont = write_error_reply(opcode, -1, "unknown stream opcode");
            break;
        }
        if (!cont) {
            exit_code = 1;
            break;
        }
    }

    stream_close_plugin(&sc);
    free(req_buf);
    free(sc.pcm_pool);
    free(sc.pending);
    free(sc.compiled);
    free(sc.reply_buf);
    return exit_code;
}

#ifdef _WIN32
static int worker_main_entry(int argc, char **argv) {
#else
int main(int argc, char **argv) {
#endif
    if (argc == 2 && strcmp(argv[1], "--stream") == 0)
        return run_stream_loop();

    if (argc >= 9 && strcmp(argv[argc - 2], "-transport") == 0) {
        if (!load_transport(argv[argc - 1])) return fail("invalid plugin transport map");
        argc -= 2;
    }

    if (argc >= 9 && bar_count && strcmp(argv[argc-2], "-automation") == 0) {
        automation_file = argv[argc-1];
        argc -= 2;
    }

    bool list_mode = argc == 3 && strcmp(argv[1], "--list") == 0;
    bool params_mode = (argc == 3 || argc == 4) && (strcmp(argv[1], "-params") == 0 || strcmp(argv[1], "--params") == 0);
    bool effect_mode = argc >= 2 && (strcmp(argv[1], "-effect") == 0 || strcmp(argv[1], "--effect") == 0);

    const char *plugin_path = NULL;
    if (list_mode || params_mode) {
        plugin_path = argv[2];
    } else if (effect_mode) {
        for (int i = 2; i < argc; ++i) {
            if ((strcmp(argv[i], "-plugin") == 0 || strcmp(argv[i], "--plugin") == 0) && i + 1 < argc) {
                plugin_path = argv[++i];
                break;
            }
        }
        if (!plugin_path)
            return fail("-effect requires -plugin");
    } else if (argc >= 7 && (argc == 7 || ((argc - 7) % 2 == 0))) {
        plugin_path = argv[1];
    } else {
        return fail("worker expects --list, -params, -effect, or <plugin> <id> <schedule> <state|-> <pcm_out> <state_out> [-param id=val ...]");
    }

    thread_role = worker_main;
    void *library = open_module(plugin_path);
    if (!library)
        return fail(module_error());
    const clap_plugin_entry_t *entry = open_entry(library, plugin_path);
    if (!entry) {
        close_module(library);
        return fail("no compatible plugin entry");
    }
    const clap_plugin_factory_t *factory = entry->get_factory(CLAP_PLUGIN_FACTORY_ID);
    if (!factory)
        return fail("the file exposes no compatible plugins");

    if (list_mode) {
        int status = list_plugins(factory);
        entry->deinit();
        close_module(library);
        return status;
    }
    if (params_mode) {
        const char *plugin_id = argc == 4 ? argv[3] : NULL;
        int status = inspect_params(factory, plugin_id);
        entry->deinit();
        close_module(library);
        return status;
    }
    if (effect_mode) {
        int status = run_effect(factory, argc - 2, argv + 2);
        entry->deinit();
        close_module(library);
        return status;
    }

    struct param_override_spec overrides[max_param_overrides] = {0};
    uint32_t override_count = 0;
    for (int i = 7; i < argc; i += 2) {
        if (strcmp(argv[i], "-param") != 0 && strcmp(argv[i], "--param") != 0) {
            free_param_overrides(overrides, override_count);
            return fail("unexpected trailing option in instrument mode");
        }
        if (override_count >= max_param_overrides) {
            free_param_overrides(overrides, override_count);
            return fail("too many -param overrides");
        }
        if (!parse_param_override(argv[i + 1], &overrides[override_count])) {
            free_param_overrides(overrides, override_count);
            return fail("invalid -param id=value specification");
        }
        ++override_count;
    }

    FILE *schedule = open_file(argv[3], "rb");
    char magic[8];
    uint32_t rate, count;
    uint64_t frames;
    if (!schedule || fread(magic, 1, sizeof(magic), schedule) != sizeof(magic) ||
        memcmp(magic, "CICCLAP2", sizeof(magic)) != 0 ||
        fread(&rate, sizeof(rate), 1, schedule) != 1 ||
        fread(&count, sizeof(count), 1, schedule) != 1 ||
        fread(&frames, sizeof(frames), 1, schedule) != 1 ||
        rate < 8000 || rate > 192000 || frames == 0 || frames > rate * (uint64_t)300 ||
        count == 0 || count > 2000000) {
        free_param_overrides(overrides, override_count);
        return fail("invalid freeze schedule");
    }
    struct scheduled_event *events = calloc(count, sizeof(*events));
    if (!events) {
        free_param_overrides(overrides, override_count);
        return fail("cannot allocate the note schedule");
    }
    for (uint32_t i = 0; i < count; ++i) {
        struct scheduled_event *event = &events[i];
        if (fread(&event->frame, sizeof(event->frame), 1, schedule) != 1 ||
            fread(event->data.midi.data, 1, 3, schedule) != 3 ||
            fread(&event->id, sizeof(event->id), 1, schedule) != 1 || event->id == 0 || event->id > INT32_MAX ||
            event->frame >= frames || (i && event->frame < events[i - 1].frame)) {
            free(events);
            free_param_overrides(overrides, override_count);
            return fail("invalid event in the freeze schedule");
        }
        event->data.midi.header.size = sizeof(event->data.midi);
        event->data.midi.header.space_id = CLAP_CORE_EVENT_SPACE_ID;
        event->data.midi.header.type = CLAP_EVENT_MIDI;
    }
    fclose(schedule);

    struct host_state host_state = {0};
    const clap_host_t host = make_host(&host_state);
    const clap_plugin_t *plugin = factory->create_plugin(factory, &host, argv[2]);
    if (!plugin || !plugin->init(plugin)) {
        free(events);
        free_param_overrides(overrides, override_count);
        return fail("could not initialize the requested plugin ID");
    }

    const clap_plugin_state_t *state = plugin->get_extension(plugin, CLAP_EXT_STATE);
    if (strcmp(argv[4], "-") != 0 && (!state || !transfer_state(plugin, state, argv[4], false))) {
        free(events);
        free_param_overrides(overrides, override_count);
        return fail("the plugin could not load its state");
    }

    clap_event_param_value_t param_events[max_param_overrides];
    bool valid_curves = load_automation(plugin);
    if (!valid_curves || !resolve_and_apply_params(plugin, overrides, override_count, param_events)) {
        free(events);
        free_param_overrides(overrides, override_count);
        return fail(valid_curves ? "could not resolve or validate -param override" :
                    "invalid automation: use an automatable parameter and values in range, with hold for switches");
    }

    const clap_plugin_audio_ports_t *audio_ports = plugin->get_extension(plugin, CLAP_EXT_AUDIO_PORTS);
    const clap_plugin_note_ports_t *note_ports = plugin->get_extension(plugin, CLAP_EXT_NOTE_PORTS);
    clap_audio_port_info_t input_info = {0};
    clap_note_port_info_t note_info = {0};
    if (!note_ports || note_ports->count(plugin, true) == 0 || !note_ports->get(plugin, 0, true, &note_info) ||
        !(note_info.supported_dialects & (CLAP_NOTE_DIALECT_CLAP | CLAP_NOTE_DIALECT_MIDI | CLAP_NOTE_DIALECT_MIDI_MPE))) {
        free(events);
        free_param_overrides(overrides, override_count);
        return fail("freeze needs CLAP notes or MIDI 1 on note port 0");
    }
    uint32_t output_count = audio_ports ? audio_ports->count(plugin, false) : 0;
    if (output_count == 0 || output_count > max_ports) {
        free(events);
        free_param_overrides(overrides, override_count);
        return fail("freeze needs one to sixteen mono or stereo output ports");
    }
    clap_audio_buffer_t outputs[max_ports] = {0};
    float output_pcm[max_ports][2][block_size];
    float *output_channels[max_ports][2];
    uint32_t primary_output = 0;
    for (uint32_t i = 0; i < output_count; ++i) {
        clap_audio_port_info_t port = {0};
        if (!audio_ports->get(plugin, i, false, &port) || (port.channel_count != 1 && port.channel_count != 2)) {
            free(events);
            free_param_overrides(overrides, override_count);
            return fail("freeze output ports must be mono or stereo");
        }
        if (port.flags & CLAP_AUDIO_PORT_IS_MAIN)
            primary_output = i;
        output_channels[i][0] = output_pcm[i][0];
        output_channels[i][1] = output_pcm[i][1];
        outputs[i] = (clap_audio_buffer_t){.data32 = output_channels[i], .channel_count = port.channel_count};
    }
    uint32_t input_count = audio_ports->count(plugin, true);
    if (input_count > 1 || (input_count == 1 && (!audio_ports->get(plugin, 0, true, &input_info) ||
         (input_info.channel_count != 1 && input_info.channel_count != 2)))) {
        free(events);
        free_param_overrides(overrides, override_count);
        return fail("freeze supports one silent mono or stereo input");
    }

    bool clap_notes = (note_info.supported_dialects & CLAP_NOTE_DIALECT_CLAP) &&
        (note_info.preferred_dialect == CLAP_NOTE_DIALECT_CLAP ||
         !(note_info.supported_dialects & (CLAP_NOTE_DIALECT_MIDI | CLAP_NOTE_DIALECT_MIDI_MPE)));
    if (clap_notes) {
        for (uint32_t i = 0; i < count; ++i) {
            struct scheduled_event *event = &events[i];
            uint8_t status = event->data.midi.data[0], key = event->data.midi.data[1], velocity = event->data.midi.data[2];
            event->data.note = (clap_event_note_t){
                .header = {.size = sizeof(clap_event_note_t), .space_id = CLAP_CORE_EVENT_SPACE_ID,
                    .type = (status & 0xf0) == 0x90 ? CLAP_EVENT_NOTE_ON : CLAP_EVENT_NOTE_OFF},
                .note_id = (int32_t)event->id, .port_index = 0, .channel = (int16_t)(status & 0xf),
                .key = key, .velocity = velocity / 127.0,
            };
        }
    }

    const clap_plugin_render_t *render = plugin->get_extension(plugin, CLAP_EXT_RENDER);
    if (render && (render->has_hard_realtime_requirement(plugin) || !render->set(plugin, CLAP_RENDER_OFFLINE))) {
        free(events);
        free_param_overrides(overrides, override_count);
        return fail("the plugin declined offline rendering");
    }
    if (!plugin->activate(plugin, rate, 1, block_size)) {
        free(events);
        free_param_overrides(overrides, override_count);
        return fail("the plugin could not start offline processing");
    }

    const clap_plugin_latency_t *latency_ext = plugin->get_extension(plugin, CLAP_EXT_LATENCY);
    uint32_t latency = latency_ext ? latency_ext->get(plugin) : 0;
    if (latency > rate * 30) {
        free(events);
        free_param_overrides(overrides, override_count);
        return fail("plugin latency exceeds thirty seconds");
    }
    FILE *pcm = open_file(argv[5], "wb");
    if (!pcm) {
        free(events);
        free_param_overrides(overrides, override_count);
        return fail("cannot open the prepared PCM output");
    }
    thread_role = worker_audio;
    if (!plugin->start_processing(plugin)) {
        fclose(pcm);
        free(events);
        free_param_overrides(overrides, override_count);
        return fail("the plugin could not start offline processing");
    }
    float output[block_size * 2];
    float silence_l[block_size] = {0}, silence_r[block_size] = {0};
    float *inputs[] = {silence_l, silence_r};
    clap_audio_buffer_t silent_input = {.data32 = inputs, .channel_count = input_info.channel_count, .constant_mask = (1u << input_info.channel_count) - 1u};
    const float *left = output_pcm[primary_output][0];
    const float *right = outputs[primary_output].channel_count == 1 ? left : output_pcm[primary_output][1];
    struct event_block block = {.clap_notes = clap_notes, .param_events = param_events, .param_count = override_count};
    clap_input_events_t in = {.ctx = &block, .size = event_count, .get = event_at};
    clap_output_events_t out = {.try_push = discard_event};
    uint32_t next = 0;
    for (uint64_t frame = 0; frame < frames + latency;) {
        uint64_t remaining = frames + latency - frame;
        uint32_t size = remaining > block_size ? block_size : (uint32_t)remaining;
        clap_event_transport_t position;
        const clap_event_transport_t *transport = offline_transport(frame, rate, &size, &position);
        block.events = events + next;
        block.param_count = (frame == 0) ? override_count : 0;
        uint32_t first = next;
        while (next < count && events[next].frame < frame + size) {
            clap_event_header_t *header = clap_notes ? &events[next].data.note.header : &events[next].data.midi.header;
            header->time = (uint32_t)(events[next].frame - frame);
            ++next;
        }
        block.count = next - first;
        for (uint32_t port = 0; port < output_count; ++port) {
            memset(output_pcm[port], 0, sizeof(output_pcm[port]));
            outputs[port].constant_mask = 0;
        }
        clap_process_t process = {
            .transport = transport, .steady_time = (int64_t)frame, .frames_count = size,
            .audio_inputs = input_count ? &silent_input : NULL, .audio_inputs_count = input_count,
            .audio_outputs = outputs, .audio_outputs_count = output_count, .in_events = &in, .out_events = &out,
        };
        if (process_automated(plugin, &process, rate) == CLAP_PROCESS_ERROR || atomic_load(&host_state.restart_requested)) {
            fclose(pcm);
            free(events);
            free_param_overrides(overrides, override_count);
            return fail("plugin processing failed or requested an audio configuration restart");
        }
        if (atomic_exchange(&host_state.callback_requested, false)) {
            thread_role = worker_main;
            plugin->on_main_thread(plugin);
            thread_role = worker_audio;
        }
        uint32_t written = 0;
        for (uint32_t i = 0; i < size; ++i) {
            if (frame + i < latency)
                continue;
            float r = right[i];
            if (!isfinite(left[i]) || !isfinite(r)) {
                fclose(pcm);
                free(events);
                free_param_overrides(overrides, override_count);
                return fail("plugin produced a non-finite sample");
            }
            output[written++] = left[i];
            output[written++] = r;
        }
        if (fwrite(output, sizeof(*output), written, pcm) != written) {
            fclose(pcm);
            free(events);
            free_param_overrides(overrides, override_count);
            return fail("cannot write the frozen PCM");
        }
        frame += size;
    }
    if (fclose(pcm) != 0) {
        free(events);
        free_param_overrides(overrides, override_count);
        return fail("cannot finish the frozen PCM");
    }
    plugin->stop_processing(plugin);
    thread_role = worker_main;
    plugin->deactivate(plugin);
    if (state && strcmp(argv[6], "-") != 0 && !transfer_state(plugin, state, argv[6], true)) {
        plugin->destroy(plugin);
        free(events);
        free_param_overrides(overrides, override_count);
        return fail("the plugin could not save its state");
    }
    const char *dialect = clap_notes ? "clap" : "midi1";
    if (entry == &vst_entry) dialect = "vst3";
#ifdef __APPLE__
    if (entry == &au_entry) dialect = "au";
#endif
    plugin->destroy(plugin);
    entry->deinit();
    close_module(library);
    free(events);
    free_param_overrides(overrides, override_count);
    printf("{\"latency_frames\":%u,\"note_dialect\":\"%s\"}\n", latency, dialect);
    return 0;
}
