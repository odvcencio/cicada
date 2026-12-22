/* A tiny deterministic CLAP stereo audio effect with parameters, latency, and state. */
#include <clap/clap.h>
#include <clap/ext/params.h>
#include <math.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>

enum { effect_delay = 32 };

typedef struct {
    clap_plugin_t plugin;
    float gain;
    float drive;
    float delay_l[effect_delay];
    float delay_r[effect_delay];
    uint32_t cursor;
} proof_effect;

static const char *features[] = {CLAP_PLUGIN_FEATURE_AUDIO_EFFECT, CLAP_PLUGIN_FEATURE_STEREO, NULL};
static const clap_plugin_descriptor_t descriptor = {
    .clap_version = CLAP_VERSION_INIT,
    .id = "dev.cicada.effect-proof",
    .name = "Cicada CLAP proof effect",
    .vendor = "Cicada",
    .version = "1",
    .features = features,
};

static bool CLAP_ABI yes(const clap_plugin_t *p) { (void)p; return true; }
static void CLAP_ABI noop(const clap_plugin_t *p) { (void)p; }
static void CLAP_ABI destroy(const clap_plugin_t *p) { free(p->plugin_data); }

static bool CLAP_ABI activate(const clap_plugin_t *p, double rate, uint32_t min, uint32_t max) {
    proof_effect *fx = p->plugin_data;
    memset(fx->delay_l, 0, sizeof(fx->delay_l));
    memset(fx->delay_r, 0, sizeof(fx->delay_r));
    fx->cursor = 0;
    return rate >= 8000.0 && rate <= 192000.0 && min >= 1 && max <= 4096;
}

static void apply_event(proof_effect *fx, const clap_event_header_t *header) {
    if (header->space_id == CLAP_CORE_EVENT_SPACE_ID && header->type == CLAP_EVENT_PARAM_VALUE) {
        const clap_event_param_value_t *ev = (const clap_event_param_value_t *)header;
        if (ev->param_id == 0) {
            double v = ev->value;
            if (v < 0.0) v = 0.0;
            if (v > 4.0) v = 4.0;
            fx->gain = (float)v;
        } else if (ev->param_id == 1) {
            double v = ev->value;
            if (v < 0.0) v = 0.0;
            if (v > 1.0) v = 1.0;
            fx->drive = (float)v;
        }
    }
}

static clap_process_status CLAP_ABI process(const clap_plugin_t *p, const clap_process_t *block) {
    proof_effect *fx = p->plugin_data;
    if (block->audio_inputs_count < 1 || block->audio_outputs_count < 1 ||
        block->audio_inputs[0].channel_count != 2 || block->audio_outputs[0].channel_count != 2)
        return CLAP_PROCESS_ERROR;

    const char *trace = getenv("CICADA_TEST_CLOCK_TRACE");
    if (trace) {
        const clap_event_transport_t *t = block->transport;
        uint32_t required = CLAP_TRANSPORT_HAS_TEMPO | CLAP_TRANSPORT_HAS_BEATS_TIMELINE |
            CLAP_TRANSPORT_HAS_SECONDS_TIMELINE | CLAP_TRANSPORT_HAS_TIME_SIGNATURE | CLAP_TRANSPORT_IS_PLAYING;
        if (!t || (t->flags & required) != required) return CLAP_PROCESS_ERROR;
        FILE *f = fopen(trace, "a");
        if (!f) return CLAP_PROCESS_ERROR;
        fprintf(f, "clap %lld %.5f %.5f %.3f %d/%d %.3f %.3f %d\n",
                llround((double)t->song_pos_seconds * 48000 / CLAP_SECTIME_FACTOR),
                (double)t->song_pos_beats / CLAP_BEATTIME_FACTOR, (double)t->bar_start / CLAP_BEATTIME_FACTOR,
                t->tempo, t->tsig_num, t->tsig_denom, (double)t->loop_start_beats / CLAP_BEATTIME_FACTOR,
                (double)t->loop_end_beats / CLAP_BEATTIME_FACTOR, !!(t->flags & CLAP_TRANSPORT_IS_LOOP_ACTIVE));
        fclose(f);
    }
    const float *in_l = block->audio_inputs[0].data32[0];
    const float *in_r = block->audio_inputs[0].data32[1];
    float *out_l = block->audio_outputs[0].data32[0];
    float *out_r = block->audio_outputs[0].data32[1];

    uint32_t next = 0;
    uint32_t event_count = block->in_events ? block->in_events->size(block->in_events) : 0;
    for (uint32_t frame = 0; frame < block->frames_count; ++frame) {
        while (next < event_count) {
            const clap_event_header_t *header = block->in_events->get(block->in_events, next);
            if (!header || header->time > frame)
                break;
            apply_event(fx, header);
            ++next;
        }
        float xl = in_l[frame];
        float xr = in_r[frame];
        if (fx->drive > 0.0f) {
            xl = xl / (1.0f + fx->drive * fabsf(xl));
            xr = xr / (1.0f + fx->drive * fabsf(xr));
        }
        xl *= fx->gain;
        xr *= fx->gain;

        out_l[frame] = fx->delay_l[fx->cursor];
        out_r[frame] = fx->delay_r[fx->cursor];
        fx->delay_l[fx->cursor] = xl;
        fx->delay_r[fx->cursor] = xr;
        fx->cursor = (fx->cursor + 1) % effect_delay;
    }
    return CLAP_PROCESS_CONTINUE;
}

static uint32_t CLAP_ABI audio_count(const clap_plugin_t *p, bool input) {
    (void)p;
    (void)input;
    return 1;
}

static bool CLAP_ABI audio_get(const clap_plugin_t *p, uint32_t index, bool input, clap_audio_port_info_t *info) {
    (void)p;
    if (index != 0)
        return false;
    info->id = input ? 0 : 1;
    snprintf(info->name, sizeof(info->name), "%s", input ? "Main Input" : "Main Output");
    info->flags = CLAP_AUDIO_PORT_IS_MAIN;
    info->channel_count = 2;
    info->port_type = CLAP_PORT_STEREO;
    info->in_place_pair = CLAP_INVALID_ID;
    return true;
}

static uint32_t CLAP_ABI params_count(const clap_plugin_t *p) {
    (void)p;
    return 2;
}

static bool CLAP_ABI params_get_info(const clap_plugin_t *p, uint32_t index, clap_param_info_t *info) {
    (void)p;
    memset(info, 0, sizeof(*info));
    if (index == 0) {
        info->id = 0;
        info->flags = CLAP_PARAM_IS_AUTOMATABLE;
        snprintf(info->name, sizeof(info->name), "Gain");
        snprintf(info->module, sizeof(info->module), "Amp");
        info->min_value = 0.0;
        info->max_value = 4.0;
        info->default_value = 1.0;
        return true;
    }
    if (index == 1) {
        info->id = 1;
        info->flags = CLAP_PARAM_IS_AUTOMATABLE;
        snprintf(info->name, sizeof(info->name), "Drive");
        snprintf(info->module, sizeof(info->module), "Saturation");
        info->min_value = 0.0;
        info->max_value = 1.0;
        info->default_value = 0.0;
        return true;
    }
    return false;
}

static bool CLAP_ABI params_get_value(const clap_plugin_t *p, clap_id id, double *out_value) {
    const proof_effect *fx = p->plugin_data;
    if (id == 0) {
        *out_value = fx->gain;
        return true;
    }
    if (id == 1) {
        *out_value = fx->drive;
        return true;
    }
    return false;
}

static bool CLAP_ABI params_value_to_text(const clap_plugin_t *p, clap_id id, double value, char *buf, uint32_t cap) {
    (void)p;
    if (cap == 0)
        return false;
    if (id == 0) {
        snprintf(buf, cap, "%.2fx", value);
        return true;
    }
    if (id == 1) {
        snprintf(buf, cap, "%.0f%%", value * 100.0);
        return true;
    }
    return false;
}

static bool CLAP_ABI params_text_to_value(const clap_plugin_t *p, clap_id id, const char *text, double *out_value) {
    (void)p;
    if (id != 0 && id != 1)
        return false;
    char *end = NULL;
    double v = strtod(text, &end);
    if (!end || end == text)
        return false;
    *out_value = v;
    return true;
}

static void CLAP_ABI params_flush(const clap_plugin_t *p, const clap_input_events_t *in, const clap_output_events_t *out) {
    (void)out;
    proof_effect *fx = p->plugin_data;
    if (!in || !in->size || !in->get)
        return;
    uint32_t count = in->size(in);
    for (uint32_t i = 0; i < count; ++i) {
        const clap_event_header_t *header = in->get(in, i);
        if (header)
            apply_event(fx, header);
    }
}

static uint32_t CLAP_ABI latency(const clap_plugin_t *p) {
    (void)p;
    return effect_delay;
}

static bool CLAP_ABI save(const clap_plugin_t *p, const clap_ostream_t *stream) {
    const proof_effect *fx = p->plugin_data;
    float vals[2] = {fx->gain, fx->drive};
    return stream->write(stream, vals, sizeof(vals)) == sizeof(vals);
}

static bool CLAP_ABI load(const clap_plugin_t *p, const clap_istream_t *stream) {
    proof_effect *fx = p->plugin_data;
    float vals[2] = {1.0f, 0.0f};
    if (stream->read(stream, vals, sizeof(vals)) != sizeof(vals))
        return false;
    fx->gain = vals[0];
    fx->drive = vals[1];
    return true;
}

static const void *CLAP_ABI extension(const clap_plugin_t *p, const char *id) {
    (void)p;
    static const clap_plugin_audio_ports_t audio = {.count = audio_count, .get = audio_get};
    static const clap_plugin_params_t params = {
        .count = params_count,
        .get_info = params_get_info,
        .get_value = params_get_value,
        .value_to_text = params_value_to_text,
        .text_to_value = params_text_to_value,
        .flush = params_flush,
    };
    static const clap_plugin_latency_t delay_frames = {.get = latency};
    static const clap_plugin_state_t state = {.save = save, .load = load};
    if (strcmp(id, CLAP_EXT_AUDIO_PORTS) == 0) return &audio;
    if (strcmp(id, CLAP_EXT_PARAMS) == 0) return &params;
    if (strcmp(id, CLAP_EXT_LATENCY) == 0) return &delay_frames;
    if (strcmp(id, CLAP_EXT_STATE) == 0) return &state;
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
    if (strcmp(id, descriptor.id) != 0)
        return NULL;
    proof_effect *fx = calloc(1, sizeof(*fx));
    if (!fx)
        return NULL;
    fx->gain = 1.0f;
    fx->drive = 0.0f;
    fx->plugin = (clap_plugin_t){
        .desc = &descriptor,
        .plugin_data = fx,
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
    return &fx->plugin;
}

static bool CLAP_ABI init(const char *path) { (void)path; return true; }
static void CLAP_ABI deinit(void) {}
static const void *CLAP_ABI factory(const char *id) {
    static const clap_plugin_factory_t f = {.get_plugin_count = count, .get_plugin_descriptor = describe, .create_plugin = create};
    return strcmp(id, CLAP_PLUGIN_FACTORY_ID) == 0 ? &f : NULL;
}

CLAP_EXPORT const clap_plugin_entry_t clap_entry = {.clap_version = CLAP_VERSION_INIT, .init = init, .deinit = deinit, .get_factory = factory};
