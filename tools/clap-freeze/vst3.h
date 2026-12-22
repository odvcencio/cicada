// VST3 adapter for the worker's existing CLAP-shaped processing loop.
// Each process owns one module. No plugin code or SDK types enter the Go host.
#pragma once
#include "vst3_host.h"

struct vst_class {
    clap_plugin_descriptor_t desc;
    struct Steinberg_PClassInfo2 info;
    char id[33];
    const char *features[2];
};

static struct {
    bool (*exit)(void);
#ifdef __APPLE__
    CFBundleRef bundle;
#endif
    Steinberg_IPluginFactory *factory;
    struct vst_class *classes;
    uint32_t count;
} vst_module;

struct vst_plugin {
    clap_plugin_t plugin;
    const struct vst_class *cls;
    Steinberg_Vst_IComponent *component;
    Steinberg_Vst_IAudioProcessor *processor;
    Steinberg_Vst_IEditController *controller;
    Steinberg_Vst_IConnectionPoint *component_link, *controller_link;
    bool separate, initialized, has_state, has_notes;
    struct vst_handler handler;
    int32_t bus_count[2];
    struct Steinberg_Vst_BusInfo buses[2][max_ports];
    struct Steinberg_Vst_ProcessSetup setup;
    struct vst_notes notes;
    struct vst_changes changes;
    struct vst_feedback feedback;
};

static struct vst_plugin *vst(const clap_plugin_t *p) {
    return p->plugin_data;
}

// The SDK's fixed-width names and display values are UTF-16, even on Linux.
static void vst_text(char *out, size_t capacity, const Steinberg_Vst_String128 text) {
    if (!capacity) return;
    size_t at = 0;
    for (int i = 0; i < 128 && text[i]; ++i) {
        uint32_t c = (uint16_t)text[i];
        if (c >= 0xd800 && c <= 0xdbff && i+1 < 128 && ((uint16_t)text[i+1] >> 10) == 0x36) {
            c = 0x10000 + ((c - 0xd800) << 10) + ((uint16_t)text[++i] - 0xdc00);
        } else if (c >= 0xd800 && c <= 0xdfff) {
            c = 0xfffd;
        }
        int n = c < 128 ? 1 : c < 2048 ? 2 : c < 65536 ? 3 : 4;
        if (at + n >= capacity) break;
        for (int j = n-1; j > 0; --j) {
            out[at+j] = (char)(0x80 | (c & 63));
            c >>= 6;
        }
        out[at] = (char)(c | (n == 1 ? 0 : n == 2 ? 0xc0 : n == 3 ? 0xe0 : 0xf0));
        at += n;
    }
    out[at] = 0;
}

static void vst_sync_controller(struct vst_plugin *v, struct vst_stream *s) {
    if (v->controller) {
        s->pos = 0;
        s->readonly = true;
        VST_CALL(v->controller, setComponentState, &s->iface);
    }
}

static bool vst_snapshot(struct vst_plugin *v, struct vst_stream *s) {
    s->iface.lpVtbl = &vst_stream_methods;
    return VST_CALL(v->component, getState, &s->iface) == Steinberg_kResultOk &&
        !s->failed && s->size > 0;
}

static bool vst_save(const clap_plugin_t *p, const clap_ostream_t *out) {
    struct vst_plugin *v = vst(p);
    struct vst_stream s = {0};
    bool ok = vst_snapshot(v, &s);
    if (ok) {
        uint8_t header[vst_state_header] = "CICVST31";
        memcpy(header+8, v->cls->info.cid, 16);
        write_u32_le(header+24, s.size);
        ok = out->write(out, header, sizeof(header)) == sizeof(header) &&
            out->write(out, s.data, s.size) == s.size;
    }
    free(s.data);
    return ok;
}

static bool vst_load(const clap_plugin_t *p, const clap_istream_t *in) {
    struct vst_plugin *v = vst(p);
    uint8_t header[vst_state_header], extra;
    if (in->read(in, header, sizeof(header)) != sizeof(header) ||
        memcmp(header, "CICVST31", 8) || memcmp(header+8, v->cls->info.cid, 16)) return false;
    uint32_t size = read_u32_le(header+24);
    if (!size || size > vst_state_limit) return false;
    struct vst_stream s = {.iface = {&vst_stream_methods}, .size = size, .readonly = true, .data = malloc(size)};
    if (!s.data) return false;
    bool ok = in->read(in, s.data, size) == size && in->read(in, &extra, 1) == 0 &&
        VST_CALL(v->component, setState, &s.iface) == Steinberg_kResultOk;
    if (ok) vst_sync_controller(v, &s);
    free(s.data);
    return ok;
}

static uint32_t vst_param_count(const clap_plugin_t *p) {
    Steinberg_Vst_IEditController *ctrl = vst(p)->controller;
    int32_t count = ctrl ? VST_CALL(ctrl, getParameterCount) : 0;
    return count > 0 ? (uint32_t)count : 0;
}

static bool vst_param_info(const clap_plugin_t *p, uint32_t index, clap_param_info_t *out) {
    struct Steinberg_Vst_ParameterInfo info = {0};
    if (VST_CALL(vst(p)->controller, getParameterInfo, index, &info) != Steinberg_kResultOk) return false;
    *out = (clap_param_info_t){.id = info.id, .max_value = 1, .default_value = info.defaultNormalizedValue};
    vst_text(out->name, sizeof(out->name), info.title);
    if (info.flags & Steinberg_Vst_ParameterInfo_ParameterFlags_kCanAutomate) out->flags |= CLAP_PARAM_IS_AUTOMATABLE;
    if (info.flags & Steinberg_Vst_ParameterInfo_ParameterFlags_kIsReadOnly) out->flags |= CLAP_PARAM_IS_READONLY;
    if (info.flags & Steinberg_Vst_ParameterInfo_ParameterFlags_kIsHidden) out->flags |= CLAP_PARAM_IS_HIDDEN;
    if (info.flags & Steinberg_Vst_ParameterInfo_ParameterFlags_kIsBypass) out->flags |= CLAP_PARAM_IS_BYPASS;
    // VST values are normalized. Only a switch has integer steps on [0,1].
    if (info.stepCount == 1) out->flags |= CLAP_PARAM_IS_STEPPED;
    return true;
}

static bool vst_param_value(const clap_plugin_t *p, clap_id id, double *value) {
    *value = VST_CALL(vst(p)->controller, getParamNormalized, id);
    return isfinite(*value);
}

static bool vst_display(const clap_plugin_t *p, clap_id id, double value, char *out, uint32_t size) {
    Steinberg_Vst_String128 text = {0};
    if (VST_CALL(vst(p)->controller, getParamStringByValue, id, value, text) != Steinberg_kResultOk) return false;
    vst_text(out, size, text);
    return true;
}

static void vst_flush(const clap_plugin_t *p, const clap_input_events_t *in, const clap_output_events_t *out) {
    (void)out;
    // The worker also delivers these overrides to process() on the first block.
    for (uint32_t i = 0; i < in->size(in); ++i) {
        const clap_event_param_value_t *param = (const clap_event_param_value_t *)in->get(in, i);
        VST_CALL(vst(p)->controller, setParamNormalized, param->param_id, param->value);
    }
}

static void vst_main(const clap_plugin_t *p) {
    struct vst_plugin *v = vst(p);
    if (!v->controller) return;
    for (int32_t i = 0; i < v->changes.count; ++i) {
        struct vst_queue *q = &v->changes.queues[i];
        VST_CALL(v->controller, setParamNormalized, q->id, q->points[q->count-1]->value);
    }
    for (int32_t i = 0; i < v->feedback.count; ++i) {
        struct vst_feedback_queue *q = &v->feedback.queues[i];
        if (q->queue.count) VST_CALL(v->controller, setParamNormalized, q->queue.id, q->value.value);
    }
}

static uint32_t vst_audio_count(const clap_plugin_t *p, bool input) {
    return vst(p)->bus_count[!input];
}

static bool vst_audio_port(const clap_plugin_t *p, uint32_t i, bool input, clap_audio_port_info_t *out) {
    if (i >= vst_audio_count(p, input)) return false;
    const struct Steinberg_Vst_BusInfo *bus = &vst(p)->buses[!input][i];
    *out = (clap_audio_port_info_t){.id = i, .channel_count = bus->channelCount};
    if (i == 0) out->flags = CLAP_AUDIO_PORT_IS_MAIN;
    return true;
}

static uint32_t vst_note_ports(const clap_plugin_t *p, bool input) {
    return input && vst(p)->has_notes;
}

static bool vst_note_port(const clap_plugin_t *p, uint32_t i, bool input, clap_note_port_info_t *out) {
    if (i >= vst_note_ports(p, input)) return false;
    *out = (clap_note_port_info_t){.supported_dialects = CLAP_NOTE_DIALECT_CLAP,
        .preferred_dialect = CLAP_NOTE_DIALECT_CLAP};
    return true;
}

static bool vst_realtime_only(const clap_plugin_t *p) {
    (void)p;
    return false;
}

static bool vst_render_mode(const clap_plugin_t *p, clap_plugin_render_mode mode) {
    vst(p)->setup.processMode = mode == CLAP_RENDER_OFFLINE ?
        Steinberg_Vst_ProcessModes_kOffline : Steinberg_Vst_ProcessModes_kRealtime;
    return true;
}

static uint32_t vst_latency(const clap_plugin_t *p) {
    return VST_CALL(vst(p)->processor, getLatencySamples);
}

static const void *vst_extension(const clap_plugin_t *p, const char *id) {
    static const clap_plugin_audio_ports_t audio = {vst_audio_count, vst_audio_port};
    static const clap_plugin_note_ports_t notes = {vst_note_ports, vst_note_port};
    static const clap_plugin_render_t render = {vst_realtime_only, vst_render_mode};
    static const clap_plugin_latency_t latency = {vst_latency};
    static const clap_plugin_state_t state = {vst_save, vst_load};
    static const clap_plugin_params_t params = {.count = vst_param_count, .get_info = vst_param_info,
        .get_value = vst_param_value, .value_to_text = vst_display, .flush = vst_flush};
    if (!strcmp(id, CLAP_EXT_AUDIO_PORTS)) return &audio;
    if (!strcmp(id, CLAP_EXT_NOTE_PORTS)) return &notes;
    if (!strcmp(id, CLAP_EXT_LATENCY)) return &latency;
    if (!strcmp(id, CLAP_EXT_RENDER)) return &render;
    if (!strcmp(id, CLAP_EXT_PARAMS) && vst(p)->controller) return &params;
    if (!strcmp(id, CLAP_EXT_STATE) && vst(p)->has_state) return &state;
    return NULL;
}

static bool vst_activate(const clap_plugin_t *p, double rate, uint32_t min, uint32_t max) {
    (void)min;
    struct vst_plugin *v = vst(p);
    v->setup.sampleRate = rate;
    v->setup.maxSamplesPerBlock = max;
    v->setup.symbolicSampleSize = Steinberg_Vst_SymbolicSampleSizes_kSample32;
    if (VST_CALL(v->processor, canProcessSampleSize, v->setup.symbolicSampleSize) != Steinberg_kResultOk ||
        VST_CALL(v->processor, setupProcessing, &v->setup) != Steinberg_kResultOk) return false;
    for (int dir = 0; dir < 2; ++dir)
        for (int i = 0; i < v->bus_count[dir]; ++i)
            VST_CALL(v->component, activateBus, Steinberg_Vst_MediaTypes_kAudio, dir, i, true);
    if (v->has_notes)
        VST_CALL(v->component, activateBus, Steinberg_Vst_MediaTypes_kEvent, Steinberg_Vst_BusDirections_kInput, 0, true);
    if (VST_CALL(v->component, setActive, true) != Steinberg_kResultOk) return false;
    atomic_store(&v->handler.active, true);
    return true;
}

static void vst_deactivate(const clap_plugin_t *p) {
    atomic_store(&vst(p)->handler.active, false);
    VST_CALL(vst(p)->component, setActive, false);
}

static bool vst_start(const clap_plugin_t *p) {
    int32_t result = VST_CALL(vst(p)->processor, setProcessing, true);
    return result == Steinberg_kResultOk || result == Steinberg_kNotImplemented;
}

static void vst_stop(const clap_plugin_t *p) {
    VST_CALL(vst(p)->processor, setProcessing, false);
}

static void vst_reset(const clap_plugin_t *p) {
    vst_stop(p);
    vst_start(p);
}

static clap_process_status vst_process(const clap_plugin_t *p, const clap_process_t *block) {
    struct vst_plugin *v = vst(p);
    if (!vst_translate(&v->notes, &v->changes, block->in_events)) return CLAP_PROCESS_ERROR;
    struct Steinberg_Vst_AudioBusBuffers buses[2][max_ports] = {0};
    for (int dir = 0; dir < 2; ++dir) {
        const clap_audio_buffer_t *audio = dir ? block->audio_outputs : block->audio_inputs;
        for (int i = 0; i < v->bus_count[dir]; ++i) {
            buses[dir][i].numChannels = audio[i].channel_count;
            buses[dir][i].Steinberg_Vst_AudioBusBuffers_channelBuffers32 = audio[i].data32;
        }
    }
    struct Steinberg_Vst_ProcessContext transport = {
        .state = Steinberg_Vst_ProcessContext_StatesAndFlags_kPlaying,
        .sampleRate = v->setup.sampleRate, .projectTimeSamples = block->steady_time,
    };
    const clap_event_transport_t *t = block->transport;
    if (t) {
        transport.state = Steinberg_Vst_ProcessContext_StatesAndFlags_kTempoValid |
                          Steinberg_Vst_ProcessContext_StatesAndFlags_kTimeSigValid |
                          Steinberg_Vst_ProcessContext_StatesAndFlags_kBarPositionValid |
                          Steinberg_Vst_ProcessContext_StatesAndFlags_kProjectTimeMusicValid |
                          Steinberg_Vst_ProcessContext_StatesAndFlags_kContTimeValid;
        if (t->flags & CLAP_TRANSPORT_IS_PLAYING)
            transport.state |= Steinberg_Vst_ProcessContext_StatesAndFlags_kPlaying;
        transport.tempo = t->tempo;
        transport.timeSigNumerator = t->tsig_num;
        transport.timeSigDenominator = t->tsig_denom;
        transport.projectTimeMusic = (double)t->song_pos_beats / CLAP_BEATTIME_FACTOR;
        transport.barPositionMusic = (double)t->bar_start / CLAP_BEATTIME_FACTOR;
        transport.projectTimeSamples = llround(t->song_pos_seconds * transport.sampleRate / CLAP_SECTIME_FACTOR);
        transport.continousTimeSamples = block->steady_time;
        if (t->flags & CLAP_TRANSPORT_IS_LOOP_ACTIVE) {
            transport.state |= Steinberg_Vst_ProcessContext_StatesAndFlags_kCycleActive |
                               Steinberg_Vst_ProcessContext_StatesAndFlags_kCycleValid;
            transport.cycleStartMusic = (double)t->loop_start_beats / CLAP_BEATTIME_FACTOR;
            transport.cycleEndMusic = (double)t->loop_end_beats / CLAP_BEATTIME_FACTOR;
        }
        for (int i = 0; i < v->notes.count; ++i) {
            struct Steinberg_Vst_Event *event = &v->notes.events[i];
            event->ppqPosition = transport.projectTimeMusic + event->sampleOffset * t->tempo / (60 * transport.sampleRate);
        }
    }
    v->feedback.count = 0;
    struct Steinberg_Vst_ProcessData data = {
        .processMode = v->setup.processMode, .symbolicSampleSize = v->setup.symbolicSampleSize,
        .numSamples = block->frames_count, .numInputs = v->bus_count[0], .numOutputs = v->bus_count[1],
        .inputs = v->bus_count[0] ? buses[0] : NULL, .outputs = buses[1],
        .inputParameterChanges = &v->changes.iface, .outputParameterChanges = &v->feedback.iface,
        .inputEvents = &v->notes.iface, .processContext = &transport
    };
    if (VST_CALL(v->processor, process, &data) != Steinberg_kResultOk) return CLAP_PROCESS_ERROR;
    if (v->changes.count || v->feedback.count) v->handler.host->request_callback(v->handler.host);
    return CLAP_PROCESS_CONTINUE;
}

static void vst_destroy(const clap_plugin_t *p) {
    struct vst_plugin *v = vst(p);
    if (v->component_link && v->controller_link) {
        VST_CALL(v->component_link, disconnect, v->controller_link);
        VST_CALL(v->controller_link, disconnect, v->component_link);
    }
    if (v->component_link) VST_CALL(v->component_link, release);
    if (v->controller_link) VST_CALL(v->controller_link, release);
    if (v->controller) {
        VST_CALL(v->controller, setComponentHandler, NULL);
        if (v->separate) VST_CALL(v->controller, terminate);
        VST_CALL(v->controller, release);
    }
    if (v->processor) VST_CALL(v->processor, release);
    if (v->component) {
        if (v->initialized) VST_CALL(v->component, terminate);
        VST_CALL(v->component, release);
    }
    free(v);
}

static bool vst_initialize(struct vst_plugin *v) {
    Steinberg_FUnknown *host = (Steinberg_FUnknown *)&vst_host;
    if (VST_CALL(vst_module.factory, createInstance, v->cls->info.cid,
                 Steinberg_Vst_IComponent_iid, (void **)&v->component) != Steinberg_kResultOk || !v->component)
        return false;
    if (VST_CALL(v->component, initialize, host) != Steinberg_kResultOk) return false;
    v->initialized = true;
    if (VST_QUERY(v->component, Steinberg_Vst_IAudioProcessor, &v->processor) != Steinberg_kResultOk ||
        !v->processor) return false;

    // Some modules expose one combined object. Only a separately instantiated
    // edit controller gets its own initialize/terminate pair and connection.
    if (VST_QUERY(v->component, Steinberg_Vst_IEditController, &v->controller) != Steinberg_kResultOk) {
        Steinberg_TUID id = {0};
        if (VST_CALL(v->component, getControllerClassId, id) == Steinberg_kResultOk) {
            if (VST_CALL(vst_module.factory, createInstance, id, Steinberg_Vst_IEditController_iid,
                         (void **)&v->controller) != Steinberg_kResultOk || !v->controller) return false;
            if (VST_CALL(v->controller, initialize, host) != Steinberg_kResultOk) {
                VST_CALL(v->controller, release);
                v->controller = NULL;
                return false;
            }
            v->separate = true;
        }
    }
    if (v->controller) VST_CALL(v->controller, setComponentHandler, &v->handler.iface);
    if (v->separate) {
        VST_QUERY(v->component, Steinberg_Vst_IConnectionPoint, &v->component_link);
        VST_QUERY(v->controller, Steinberg_Vst_IConnectionPoint, &v->controller_link);
        if (v->component_link && v->controller_link) {
            VST_CALL(v->component_link, connect, v->controller_link);
            VST_CALL(v->controller_link, connect, v->component_link);
        }
    }
    struct vst_stream initial = {0};
    v->has_state = vst_snapshot(v, &initial);
    if (v->has_state) vst_sync_controller(v, &initial);
    free(initial.data);

    v->notes.iface.lpVtbl = &vst_note_methods;
    v->changes.iface.lpVtbl = &vst_changes_methods;
    v->feedback.iface.lpVtbl = &vst_feedback_methods;
    v->has_notes = VST_CALL(v->component, getBusCount, Steinberg_Vst_MediaTypes_kEvent,
                            Steinberg_Vst_BusDirections_kInput) > 0;
    for (int dir = 0; dir < 2; ++dir) {
        int32_t n = VST_CALL(v->component, getBusCount, Steinberg_Vst_MediaTypes_kAudio, dir);
        if (n < 0 || n > max_ports) return false;
        v->bus_count[dir] = n;
        for (int i = 0; i < n; ++i)
            if (VST_CALL(v->component, getBusInfo, Steinberg_Vst_MediaTypes_kAudio,
                         dir, i, &v->buses[dir][i]) != Steinberg_kResultOk) return false;
    }
    return true;
}

static bool vst_ready(const clap_plugin_t *p) { return vst(p)->initialized; }

static const clap_plugin_t *vst_create(const clap_plugin_factory_t *factory,
                                       const clap_host_t *host, const char *id) {
    (void)factory;
    for (uint32_t i = 0; i < vst_module.count; ++i) {
        if (strcmp(vst_module.classes[i].id, id)) continue;
        struct vst_plugin *v = calloc(1, sizeof(*v));
        if (!v) return NULL;
        v->cls = &vst_module.classes[i];
        v->handler.iface.lpVtbl = &vst_handler_methods;
        v->handler.host = host;
        atomic_init(&v->handler.active, false);
        v->plugin = (clap_plugin_t){
            .desc = &v->cls->desc, .plugin_data = v, .init = vst_ready, .destroy = vst_destroy,
            .activate = vst_activate, .deactivate = vst_deactivate, .start_processing = vst_start,
            .stop_processing = vst_stop, .reset = vst_reset, .process = vst_process,
            .get_extension = vst_extension, .on_main_thread = vst_main,
        };
        if (!vst_initialize(v)) {
            vst_destroy(&v->plugin);
            return NULL;
        }
        return &v->plugin;
    }
    return NULL;
}

static uint32_t vst_count(const clap_plugin_factory_t *f) {
    (void)f;
    return vst_module.count;
}

static const clap_plugin_descriptor_t *vst_descriptor(const clap_plugin_factory_t *f, uint32_t i) {
    (void)f;
    return i < vst_module.count ? &vst_module.classes[i].desc : NULL;
}

static const void *vst_factory(const char *id) {
    static const clap_plugin_factory_t factory = {vst_count, vst_descriptor, vst_create};
    return !strcmp(id, CLAP_PLUGIN_FACTORY_ID) ? &factory : NULL;
}

static void vst_close(void) {
    free(vst_module.classes);
    if (vst_module.factory) VST_CALL(vst_module.factory, release);
    if (vst_module.exit) vst_module.exit();
#ifdef __APPLE__
    if (vst_module.bundle) CFRelease(vst_module.bundle);
#endif
    memset(&vst_module, 0, sizeof(vst_module));
}

static bool vst_scan(void) {
    Steinberg_IPluginFactory *f = vst_module.factory;
    if (!f) return false;
    int32_t count = VST_CALL(f, countClasses);
    if (count < 1 || count > 2048) return false;
    vst_module.classes = calloc(count, sizeof(*vst_module.classes));
    if (!vst_module.classes) return false;
    struct Steinberg_PFactoryInfo vendor = {0};
    VST_CALL(f, getFactoryInfo, &vendor);
    Steinberg_IPluginFactory3 *f3 = NULL;
    if (VST_QUERY(f, Steinberg_IPluginFactory3, &f3) == Steinberg_kResultOk && f3) {
        VST_CALL(f3, setHostContext, (Steinberg_FUnknown *)&vst_host);
        VST_CALL(f3, release);
    }
    Steinberg_IPluginFactory2 *f2 = NULL;
    VST_QUERY(f, Steinberg_IPluginFactory2, &f2);
    for (int i = 0; i < count; ++i) {
        struct vst_class *cls = &vst_module.classes[vst_module.count];
        struct Steinberg_PClassInfo2 *info = &cls->info;
        memset(info, 0, sizeof(*info));
        if (!f2 || VST_CALL(f2, getClassInfo2, i, info) != Steinberg_kResultOk) {
            struct Steinberg_PClassInfo base = {0};
            if (VST_CALL(f, getClassInfo, i, &base) != Steinberg_kResultOk) continue;
            memcpy(info->category, base.category, sizeof(base.category));
            memcpy(info->cid, base.cid, sizeof(base.cid));
            memcpy(info->name, base.name, sizeof(base.name));
        }
        if (strncmp(info->category, "Audio Module Class", sizeof(info->category))) continue;
        for (int j = 0; j < 16; ++j)
            snprintf(cls->id + j*2, 3, "%02X", (unsigned char)info->cid[j]);
        if (!info->vendor[0]) memcpy(info->vendor, vendor.vendor, sizeof(info->vendor));
        info->vendor[sizeof(info->vendor)-1] = info->name[sizeof(info->name)-1] = 0;
        info->version[sizeof(info->version)-1] = info->subCategories[sizeof(info->subCategories)-1] = 0;
        cls->features[0] = strstr(info->subCategories, "Instrument") ? "instrument" : "audio-effect";
        cls->desc = (clap_plugin_descriptor_t){
            .clap_version = CLAP_VERSION_INIT, .id = cls->id, .name = info->name,
            .vendor = info->vendor, .version = info->version, .features = cls->features
        };
        ++vst_module.count;
    }
    if (f2) VST_CALL(f2, release);
    return vst_module.count > 0;
}

static const clap_plugin_entry_t vst_entry = {
    .clap_version = CLAP_VERSION_INIT, .deinit = vst_close, .get_factory = vst_factory
};

static const clap_plugin_entry_t *vst_open(void *library, const char *path) {
    (void)path;
    Steinberg_IPluginFactory *(*factory)(void) = module_symbol(library, "GetPluginFactory");
    if (!factory) return NULL;
#ifdef _WIN32
    bool (*enter)(void) = module_symbol(library, "InitDll");
    bool (*leave)(void) = module_symbol(library, "ExitDll");
    if (enter && !enter()) return NULL;
#elif defined(__APPLE__)
    bool (*enter)(CFBundleRef) = module_symbol(library, "bundleEntry");
    bool (*leave)(void) = module_symbol(library, "bundleExit");
    if (!enter || !leave) return NULL;
    CFURLRef url = CFURLCreateFromFileSystemRepresentation(NULL, (const UInt8 *)path, strlen(path), true);
    if (!url) return NULL;
    CFBundleRef bundle = CFBundleCreate(NULL, url);
    CFRelease(url);
    if (!bundle) return NULL;
    if (!enter(bundle)) {
        CFRelease(bundle);
        return NULL;
    }
    vst_module.bundle = bundle;
#else
    bool (*enter)(void *) = module_symbol(library, "ModuleEntry");
    bool (*leave)(void) = module_symbol(library, "ModuleExit");
    if (!enter || !leave || !enter(library)) return NULL;
#endif
    vst_module.exit = leave;
    vst_module.factory = factory();
    if (!vst_scan()) {
        vst_close();
        return NULL;
    }
    return &vst_entry;
}
