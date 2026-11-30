/* An offline CLAP worker. Loading a plugin never puts it in Cicada's audio
 * callback or in Studio's process. The worker owns the whole plugin lifecycle.
 */
#include <clap/clap.h>
#include <clap/ext/render.h>
#include <clap/ext/thread-check.h>
#include <dlfcn.h>
#include <math.h>
#include <stdatomic.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

enum { block_size = 512, max_outputs = 16 };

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
};

enum thread_role { worker_other, worker_main, worker_audio };
static _Thread_local enum thread_role thread_role;

struct host_state {
    atomic_bool callback_requested;
    atomic_bool restart_requested;
};

static int fail(const char *message) {
    fprintf(stderr, "CLAP freeze: %s\n", message);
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

static const void *CLAP_ABI host_extension(const clap_host_t *host, const char *id) {
    (void)host;
    static const clap_host_thread_check_t threads = {.is_main_thread = host_is_main, .is_audio_thread = host_is_audio};
    return strcmp(id, CLAP_EXT_THREAD_CHECK) == 0 ? &threads : NULL;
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
    return ((const struct event_block *)list->ctx)->count;
}

static const clap_event_header_t *CLAP_ABI event_at(const clap_input_events_t *list, uint32_t i) {
    const struct event_block *block = list->ctx;
    if (i >= block->count)
        return NULL;
    return block->clap_notes ? &block->events[i].data.note.header : &block->events[i].data.midi.header;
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
    FILE *file = fopen(path, writing ? "wb" : "rb");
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
        printf("{\"id\":"); json_string(descriptor->id);
        printf(",\"name\":"); json_string(descriptor->name);
        printf(",\"vendor\":"); json_string(descriptor->vendor);
        printf(",\"version\":"); json_string(descriptor->version);
        printf(",\"features\":[");
        for (uint32_t j = 0; descriptor->features && j < 128 && descriptor->features[j]; ++j) {
            if (j)
                putchar(',');
            json_string(descriptor->features[j]);
        }
        printf("]}");
    }
    puts("]}");
    return 0;
}

int main(int argc, char **argv) {
    bool inspect = argc == 3 && strcmp(argv[1], "--list") == 0;
    if (!inspect && argc != 7)
        return fail("worker expects plugin, ID, schedule, state or -, PCM output, and state output");
    thread_role = worker_main;
    const char *plugin_path = inspect ? argv[2] : argv[1];
    void *library = dlopen(plugin_path, RTLD_NOW | RTLD_LOCAL);
    if (!library)
        return fail(dlerror());
    const clap_plugin_entry_t *entry = dlsym(library, "clap_entry");
    if (!entry || !clap_version_is_compatible(entry->clap_version) || !entry->init(plugin_path))
        return fail("the file has no compatible CLAP entry");
    const clap_plugin_factory_t *factory = entry->get_factory(CLAP_PLUGIN_FACTORY_ID);
    if (!factory)
        return fail("the file exposes no CLAP plugins");
    if (inspect) {
        int status = list_plugins(factory);
        entry->deinit();
        dlclose(library);
        return status;
    }
    FILE *schedule = fopen(argv[3], "rb");
    char magic[8];
    uint32_t rate, count;
    uint64_t frames;
    if (!schedule || fread(magic, 1, sizeof(magic), schedule) != sizeof(magic) ||
        memcmp(magic, "CICCLAP2", sizeof(magic)) != 0 ||
        fread(&rate, sizeof(rate), 1, schedule) != 1 ||
        fread(&count, sizeof(count), 1, schedule) != 1 ||
        fread(&frames, sizeof(frames), 1, schedule) != 1 ||
        rate < 8000 || rate > 192000 || frames == 0 || frames > rate * (uint64_t)300 ||
        count == 0 || count > 2000000)
        return fail("invalid freeze schedule");
    struct scheduled_event *events = calloc(count, sizeof(*events));
    if (!events)
        return fail("cannot allocate the note schedule");
    for (uint32_t i = 0; i < count; ++i) {
        struct scheduled_event *event = &events[i];
        if (fread(&event->frame, sizeof(event->frame), 1, schedule) != 1 ||
            fread(event->data.midi.data, 1, 3, schedule) != 3 ||
            fread(&event->id, sizeof(event->id), 1, schedule) != 1 || event->id == 0 || event->id > INT32_MAX ||
            event->frame >= frames || (i && event->frame < events[i - 1].frame))
            return fail("invalid event in the freeze schedule");
        event->data.midi.header.size = sizeof(event->data.midi);
        event->data.midi.header.space_id = CLAP_CORE_EVENT_SPACE_ID;
        event->data.midi.header.type = CLAP_EVENT_MIDI;
    }
    fclose(schedule);

    struct host_state host_state = {0};
    const clap_host_t host = {
        .clap_version = CLAP_VERSION_INIT,
        .host_data = &host_state,
        .name = "Cicada Freeze",
        .vendor = "Cicada",
        .url = "https://github.com/odvcencio/cicada",
        .version = "1",
        .get_extension = host_extension,
        .request_restart = host_restart,
        .request_process = host_process,
        .request_callback = host_callback,
    };
    const clap_plugin_t *plugin = factory->create_plugin(factory, &host, argv[2]);
    if (!plugin || !plugin->init(plugin))
        return fail("could not initialize the requested plugin ID");

    const clap_plugin_state_t *state = plugin->get_extension(plugin, CLAP_EXT_STATE);
    if (strcmp(argv[4], "-") != 0 && (!state || !transfer_state(plugin, state, argv[4], false)))
        return fail("the plugin could not load its state");
    if (state && !transfer_state(plugin, state, argv[6], true))
        return fail("the plugin could not save its state");

    const clap_plugin_audio_ports_t *audio_ports = plugin->get_extension(plugin, CLAP_EXT_AUDIO_PORTS);
    const clap_plugin_note_ports_t *note_ports = plugin->get_extension(plugin, CLAP_EXT_NOTE_PORTS);
    clap_audio_port_info_t input_info = {0};
    clap_note_port_info_t note_info = {0};
    if (!note_ports || note_ports->count(plugin, true) == 0 || !note_ports->get(plugin, 0, true, &note_info) ||
        !(note_info.supported_dialects & (CLAP_NOTE_DIALECT_CLAP | CLAP_NOTE_DIALECT_MIDI | CLAP_NOTE_DIALECT_MIDI_MPE)))
        return fail("freeze needs CLAP notes or MIDI 1 on note port 0");
    uint32_t output_count = audio_ports ? audio_ports->count(plugin, false) : 0;
    if (output_count == 0 || output_count > max_outputs)
        return fail("freeze needs one to sixteen mono or stereo output ports");
    clap_audio_buffer_t outputs[max_outputs] = {0};
    float output_pcm[max_outputs][2][block_size];
    float *output_channels[max_outputs][2];
    uint32_t primary_output = 0;
    for (uint32_t i = 0; i < output_count; ++i) {
        clap_audio_port_info_t port = {0};
        if (!audio_ports->get(plugin, i, false, &port) || (port.channel_count != 1 && port.channel_count != 2))
            return fail("freeze output ports must be mono or stereo");
        if (port.flags & CLAP_AUDIO_PORT_IS_MAIN)
            primary_output = i;
        output_channels[i][0] = output_pcm[i][0];
        output_channels[i][1] = output_pcm[i][1];
        outputs[i] = (clap_audio_buffer_t){.data32 = output_channels[i], .channel_count = port.channel_count};
    }
    uint32_t input_count = audio_ports->count(plugin, true);
    if (input_count > 1 || (input_count == 1 && (!audio_ports->get(plugin, 0, true, &input_info) ||
         (input_info.channel_count != 1 && input_info.channel_count != 2))))
        return fail("freeze supports one silent mono or stereo input");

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
    if (render && (render->has_hard_realtime_requirement(plugin) || !render->set(plugin, CLAP_RENDER_OFFLINE)))
        return fail("the plugin declined offline rendering");
    if (!plugin->activate(plugin, rate, 1, block_size))
        return fail("the plugin could not start offline processing");

    const clap_plugin_latency_t *latency_ext = plugin->get_extension(plugin, CLAP_EXT_LATENCY);
    uint32_t latency = latency_ext ? latency_ext->get(plugin) : 0;
    if (latency > rate * 30)
        return fail("plugin latency exceeds thirty seconds");
    FILE *pcm = fopen(argv[5], "wb");
    if (!pcm)
        return fail("cannot open the prepared PCM output");
    thread_role = worker_audio;
    if (!plugin->start_processing(plugin))
        return fail("the plugin could not start offline processing");
    float output[block_size * 2];
    float silence_l[block_size] = {0}, silence_r[block_size] = {0};
    float *inputs[] = {silence_l, silence_r};
    clap_audio_buffer_t silent_input = {.data32 = inputs, .channel_count = input_info.channel_count, .constant_mask = (1u << input_info.channel_count) - 1u};
    const float *left = output_pcm[primary_output][0];
    const float *right = outputs[primary_output].channel_count == 1 ? left : output_pcm[primary_output][1];
    struct event_block block = {.clap_notes = clap_notes};
    clap_input_events_t in = {.ctx = &block, .size = event_count, .get = event_at};
    clap_output_events_t out = {.try_push = discard_event};
    uint32_t next = 0;
    for (uint64_t frame = 0; frame < frames + latency;) {
        uint64_t remaining = frames + latency - frame;
        uint32_t size = remaining > block_size ? block_size : (uint32_t)remaining;
        block.events = events + next;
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
            .steady_time = (int64_t)frame, .frames_count = size,
            .audio_inputs = input_count ? &silent_input : NULL, .audio_inputs_count = input_count,
            .audio_outputs = outputs, .audio_outputs_count = output_count, .in_events = &in, .out_events = &out,
        };
        if (plugin->process(plugin, &process) == CLAP_PROCESS_ERROR || atomic_load(&host_state.restart_requested))
            return fail("plugin processing failed or requested an audio configuration restart");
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
            if (!isfinite(left[i]) || !isfinite(r))
                return fail("plugin produced a non-finite sample");
            output[written++] = left[i];
            output[written++] = r;
        }
        if (fwrite(output, sizeof(*output), written, pcm) != written)
            return fail("cannot write the frozen PCM");
        frame += size;
    }
    if (fclose(pcm) != 0)
        return fail("cannot finish the frozen PCM");
    plugin->stop_processing(plugin);
    thread_role = worker_main;
    plugin->deactivate(plugin);
    plugin->destroy(plugin);
    entry->deinit();
    dlclose(library);
    free(events);
    printf("{\"latency_frames\":%u,\"note_dialect\":\"%s\"}\n", latency, clap_notes ? "clap" : "midi1");
    return 0;
}
