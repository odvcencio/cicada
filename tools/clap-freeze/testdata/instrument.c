/* A tiny CLAP test instrument with latency and a persisted scalar state. */
#include <clap/clap.h>
#include <stdlib.h>
#include <string.h>

enum { delay = 64 };

typedef struct {
    clap_plugin_t plugin;
    float gain, level;
    float buffer[delay];
    uint32_t cursor;
    int32_t note_id;
} instrument;

static const char *features[] = {CLAP_PLUGIN_FEATURE_INSTRUMENT, NULL};
static const clap_plugin_descriptor_t descriptor = {
    .clap_version = CLAP_VERSION_INIT,
    .id = "dev.cicada.freeze-proof",
    .name = "Cicada CLAP proof instrument",
    .vendor = "Cicada",
    .version = "1",
    .features = features,
};

static bool CLAP_ABI yes(const clap_plugin_t *p) { (void)p; return true; }
static void CLAP_ABI noop(const clap_plugin_t *p) { (void)p; }
static void CLAP_ABI destroy(const clap_plugin_t *p) { free(p->plugin_data); }
static bool CLAP_ABI activate(const clap_plugin_t *p, double rate, uint32_t min, uint32_t max) {
    (void)p;
    return rate == 48000 && min == 1 && max == 512;
}

static clap_process_status CLAP_ABI process(const clap_plugin_t *p, const clap_process_t *block) {
    instrument *voice = p->plugin_data;
#ifdef TEST_CLAP_NOTES
    if (block->audio_inputs_count != 1 || block->audio_inputs[0].channel_count != 2)
        return CLAP_PROCESS_ERROR;
#endif
    uint32_t next = 0;
    for (uint32_t frame = 0; frame < block->frames_count; frame++) {
        while (next < block->in_events->size(block->in_events)) {
            const clap_event_header_t *header = block->in_events->get(block->in_events, next);
            if (header->time != frame)
                break;
#ifdef TEST_CLAP_NOTES
            if (header->type == CLAP_EVENT_NOTE_ON) {
                const clap_event_note_t *note = (const clap_event_note_t *)header;
                if (note->note_id <= 0)
                    return CLAP_PROCESS_ERROR;
                voice->note_id = note->note_id;
                voice->level = voice->gain * (float)note->velocity;
            } else if (header->type == CLAP_EVENT_NOTE_OFF) {
                const clap_event_note_t *note = (const clap_event_note_t *)header;
                if (note->note_id != voice->note_id)
                    return CLAP_PROCESS_ERROR;
                voice->level = 0;
            }
#else
            if (header->type == CLAP_EVENT_MIDI) {
                const clap_event_midi_t *event = (const clap_event_midi_t *)header;
                if ((event->data[0] & 0xf0) == 0x90)
                    voice->level = voice->gain * event->data[2] / 127.f;
                else
                    voice->level = 0;
            }
#endif
            ++next;
        }
        block->audio_outputs[0].data32[0][frame] = voice->buffer[voice->cursor];
        voice->buffer[voice->cursor] = voice->level;
        voice->cursor = (voice->cursor + 1) % delay;
    }
    return CLAP_PROCESS_CONTINUE;
}

static uint32_t CLAP_ABI audio_count(const clap_plugin_t *p, bool input) {
    (void)p;
#ifdef TEST_CLAP_NOTES
    (void)input;
    return 1;
#else
    return input ? 0 : 1;
#endif
}
static bool CLAP_ABI audio_get(const clap_plugin_t *p, uint32_t index, bool input, clap_audio_port_info_t *info) {
    (void)p;
#ifdef TEST_CLAP_NOTES
    if (index)
        return false;
    info->channel_count = input ? 2 : 1;
#else
    if (index || input)
        return false;
    info->channel_count = 1;
#endif
    return true;
}
static uint32_t CLAP_ABI note_count(const clap_plugin_t *p, bool input) {
    (void)p;
    return input ? 1 : 0;
}
static bool CLAP_ABI note_get(const clap_plugin_t *p, uint32_t index, bool input, clap_note_port_info_t *info) {
    (void)p;
    if (index || !input)
        return false;
#ifdef TEST_CLAP_NOTES
    info->supported_dialects = CLAP_NOTE_DIALECT_CLAP;
    info->preferred_dialect = CLAP_NOTE_DIALECT_CLAP;
#else
    info->supported_dialects = CLAP_NOTE_DIALECT_MIDI;
#endif
    return true;
}
static uint32_t CLAP_ABI latency(const clap_plugin_t *p) { (void)p; return delay; }
static bool CLAP_ABI save(const clap_plugin_t *p, const clap_ostream_t *stream) {
    return stream->write(stream, &((instrument *)p->plugin_data)->gain, sizeof(float)) == sizeof(float);
}
static bool CLAP_ABI load(const clap_plugin_t *p, const clap_istream_t *stream) {
    return stream->read(stream, &((instrument *)p->plugin_data)->gain, sizeof(float)) == sizeof(float);
}
static const void *CLAP_ABI extension(const clap_plugin_t *p, const char *id) {
    (void)p;
    static const clap_plugin_audio_ports_t audio = {.count = audio_count, .get = audio_get};
    static const clap_plugin_note_ports_t notes = {.count = note_count, .get = note_get};
    static const clap_plugin_latency_t delay_frames = {.get = latency};
    static const clap_plugin_state_t state = {.save = save, .load = load};
    if (!strcmp(id, CLAP_EXT_AUDIO_PORTS)) return &audio;
    if (!strcmp(id, CLAP_EXT_NOTE_PORTS)) return &notes;
    if (!strcmp(id, CLAP_EXT_LATENCY)) return &delay_frames;
    if (!strcmp(id, CLAP_EXT_STATE)) return &state;
    return NULL;
}
static uint32_t CLAP_ABI count(const clap_plugin_factory_t *f) { (void)f; return 1; }
static const clap_plugin_descriptor_t *CLAP_ABI describe(const clap_plugin_factory_t *f, uint32_t i) {
    (void)f;
    return i == 0 ? &descriptor : NULL;
}
static const clap_plugin_t *CLAP_ABI create(const clap_plugin_factory_t *f, const clap_host_t *host, const char *id) {
    (void)f;
    (void)host;
    if (strcmp(id, descriptor.id))
        return NULL;
    instrument *voice = calloc(1, sizeof(*voice));
    if (!voice)
        return NULL;
    voice->gain = .2f;
    voice->plugin = (clap_plugin_t){
        .desc = &descriptor,
        .plugin_data = voice,
        .init = yes,
        .destroy = destroy,
        .activate = activate,
        .deactivate = noop,
        .start_processing = yes,
        .stop_processing = noop,
        .reset = noop,
        .process = process,
        .get_extension = extension,
        .on_main_thread = noop,
    };
    return &voice->plugin;
}
static bool CLAP_ABI init(const char *path) { (void)path; return true; }
static void CLAP_ABI deinit(void) {}
static const void *CLAP_ABI factory(const char *id) {
    static const clap_plugin_factory_t f = {.get_plugin_count = count, .get_plugin_descriptor = describe, .create_plugin = create};
    return !strcmp(id, CLAP_PLUGIN_FACTORY_ID) ? &f : NULL;
}
CLAP_EXPORT const clap_plugin_entry_t clap_entry = {.clap_version = CLAP_VERSION_INIT, .init = init, .deinit = deinit, .get_factory = factory};
