// AUv2 components with a factory function in the selected .component bundle.
// Register that exact factory in this worker only. A system-wide lookup by
// type alone could run a different binary from the one pinned in the preset.
#pragma once
#include <AudioToolbox/AudioToolbox.h>

struct au_class {
    clap_plugin_descriptor_t desc;
    const char *features[2];
    AudioComponentDescription type;
    AudioComponentFactoryFunction factory;
    uint32_t version;
    char id[15], name[256], vendor[128], version_text[32];
};
static struct au_class *au_classes;
static uint32_t au_count;

struct au_plugin {
    clap_plugin_t plugin;
    AudioUnit unit;
    bool instrument, midi;
    double rate;
    uint32_t param_count;
    AudioUnitParameterID *ids;
    const clap_process_t *block;
    uint32_t offset, length;
    double frame, next_frame;
    bool changed, playing;
};

static struct au_plugin *au(const clap_plugin_t *p) { return p->plugin_data; }

static uint32_t au_param_count(const clap_plugin_t *p) { return au(p)->param_count; }

static bool au_info(const clap_plugin_t *p, uint32_t index, clap_param_info_t *out) {
    struct au_plugin *a = au(p);
    if (index >= a->param_count) return false;
    AudioUnitParameterID id = a->ids[index];
    AudioUnitParameterInfo info = {0};
    UInt32 size = sizeof(info);
    if (AudioUnitGetProperty(a->unit, kAudioUnitProperty_ParameterInfo, kAudioUnitScope_Global,
                             id, &info, &size) != noErr) return false;
    *out = (clap_param_info_t){.id = id, .min_value = info.minValue, .max_value = info.maxValue,
        .default_value = info.defaultValue};
    if (info.flags & kAudioUnitParameterFlag_HasCFNameString && info.cfNameString) {
        CFStringGetCString(info.cfNameString, out->name, sizeof(out->name), kCFStringEncodingUTF8);
        if (info.flags & kAudioUnitParameterFlag_CFNameRelease) CFRelease(info.cfNameString);
    }
    if (!out->name[0]) snprintf(out->name, sizeof(out->name), "%.*s", (int)sizeof(info.name), info.name);
    if (info.unit == kAudioUnitParameterUnit_Boolean || info.unit == kAudioUnitParameterUnit_Indexed)
        out->flags |= CLAP_PARAM_IS_STEPPED;
    if (!(info.flags & kAudioUnitParameterFlag_IsWritable)) out->flags |= CLAP_PARAM_IS_READONLY;
    else if (!(info.flags & kAudioUnitParameterFlag_NonRealTime)) out->flags |= CLAP_PARAM_IS_AUTOMATABLE;
    return true;
}

static bool au_value(const clap_plugin_t *p, clap_id id, double *out) {
    AudioUnitParameterValue val;
    if (AudioUnitGetParameter(au(p)->unit, id, kAudioUnitScope_Global, 0, &val)) return false;
    *out = val;
    return true;
}

static OSStatus au_event(struct au_plugin *a, const clap_event_header_t *event) {
    if (event->space_id != CLAP_CORE_EVENT_SPACE_ID) return noErr;
    if (event->type == CLAP_EVENT_PARAM_VALUE) {
        const clap_event_param_value_t *v = (const void *)event;
        return AudioUnitSetParameter(a->unit, v->param_id, kAudioUnitScope_Global, 0, (Float32)v->value, 0);
    }
    if (event->type == CLAP_EVENT_MIDI && a->midi) {
        const clap_event_midi_t *m = (const void *)event;
        return MusicDeviceMIDIEvent(a->unit, m->data[0], m->data[1], m->data[2], 0);
    }
    return noErr;
}

static void au_flush(const clap_plugin_t *p, const clap_input_events_t *in, const clap_output_events_t *out) {
    (void)out;
    for (uint32_t i = 0; i < in->size(in); ++i) au_event(au(p), in->get(in, i));
}

static OSStatus au_input(void *ctx, AudioUnitRenderActionFlags *flags, const AudioTimeStamp *time,
                         UInt32 bus, UInt32 frames, AudioBufferList *data) {
    (void)flags; (void)time;
    struct au_plugin *a = ctx;
    if (!a->block || bus || !data || data->mNumberBuffers != 2 || frames > a->length ||
        !a->block->audio_inputs_count) return kAudio_ParamError;
    for (int ch = 0; ch < 2; ++ch) {
        AudioBuffer *buf = &data->mBuffers[ch];
        float *src = a->block->audio_inputs[0].data32[ch] + a->offset;
        if (!buf->mData) buf->mData = src;
        else if (buf->mDataByteSize >= frames * sizeof(float)) memcpy(buf->mData, src, frames * sizeof(float));
        else return kAudio_ParamError;
        buf->mDataByteSize = frames * sizeof(float);
        buf->mNumberChannels = 1;
    }
    return noErr;
}

static OSStatus au_beat(void *ctx, Float64 *beat, Float64 *tempo) {
    struct au_plugin *a = ctx;
    const clap_event_transport_t *t = a->block ? a->block->transport : NULL;
    if (!t) return kAudio_ParamError;
    if (beat) *beat = (double)t->song_pos_beats / CLAP_BEATTIME_FACTOR + a->offset * t->tempo / (a->rate * 60);
    if (tempo) *tempo = t->tempo;
    return noErr;
}

static OSStatus au_meter(void *ctx, UInt32 *next, Float32 *num, UInt32 *den, Float64 *down) {
    struct au_plugin *a = ctx;
    double beat;
    if (au_beat(ctx, &beat, NULL)) return kAudio_ParamError;
    const clap_event_transport_t *t = a->block->transport;
    if (num) *num = t->tsig_num;
    if (den) *den = t->tsig_denom;
    if (down) *down = (double)t->bar_start / CLAP_BEATTIME_FACTOR;
    if (next) *next = (UInt32)llround((ceil(beat) - beat) * 60 * a->rate / t->tempo);
    return noErr;
}

static OSStatus au_position(void *ctx, Boolean *playing, Boolean *changed, Float64 *frame,
                            Boolean *cycling, Float64 *start, Float64 *end) {
    struct au_plugin *a = ctx;
    const clap_event_transport_t *t = a->block ? a->block->transport : NULL;
    if (!t) return kAudio_ParamError;
    if (playing) *playing = a->playing;
    if (changed) *changed = a->changed && !a->offset;
    if (frame) *frame = a->frame + a->offset;
    if (cycling) *cycling = !!(t->flags & CLAP_TRANSPORT_IS_LOOP_ACTIVE);
    if (start) *start = (double)t->loop_start_beats / CLAP_BEATTIME_FACTOR;
    if (end) *end = (double)t->loop_end_beats / CLAP_BEATTIME_FACTOR;
    return noErr;
}

static bool au_activate(const clap_plugin_t *p, double rate, uint32_t min, uint32_t max) {
    (void)min;
    struct au_plugin *a = au(p);
    a->rate = rate;
    AudioStreamBasicDescription format = {.mSampleRate = rate, .mFormatID = kAudioFormatLinearPCM,
        .mFormatFlags = kAudioFormatFlagsNativeFloatPacked | kAudioFormatFlagIsNonInterleaved,
        .mBytesPerPacket = 4, .mFramesPerPacket = 1, .mBytesPerFrame = 4, .mChannelsPerFrame = 2, .mBitsPerChannel = 32};
    if (AudioUnitSetProperty(a->unit, kAudioUnitProperty_MaximumFramesPerSlice, kAudioUnitScope_Global,
                             0, &max, sizeof(max)) ||
        AudioUnitSetProperty(a->unit, kAudioUnitProperty_StreamFormat, kAudioUnitScope_Output,
                             0, &format, sizeof(format))) return false;
    if (!a->instrument) {
        AURenderCallbackStruct cb = {au_input, a};
        if (AudioUnitSetProperty(a->unit, kAudioUnitProperty_StreamFormat, kAudioUnitScope_Input,
                                 0, &format, sizeof(format)) ||
            AudioUnitSetProperty(a->unit, kAudioUnitProperty_SetRenderCallback, kAudioUnitScope_Input,
                                 0, &cb, sizeof(cb))) return false;
    }
    HostCallbackInfo host = {.hostUserData = a, .beatAndTempoProc = au_beat,
        .musicalTimeLocationProc = au_meter, .transportStateProc = au_position};
    AudioUnitSetProperty(a->unit, kAudioUnitProperty_HostCallbacks, kAudioUnitScope_Global, 0, &host, sizeof(host));
    return AudioUnitInitialize(a->unit) == noErr;
}

static void au_deactivate(const clap_plugin_t *p) { AudioUnitUninitialize(au(p)->unit); }
static bool au_yes(const clap_plugin_t *p) { (void)p; return true; }
static void au_noop(const clap_plugin_t *p) { (void)p; }
static void au_reset(const clap_plugin_t *p) { AudioUnitReset(au(p)->unit, kAudioUnitScope_Global, 0); }

static bool au_render(struct au_plugin *a, uint32_t end) {
    const clap_process_t *block = a->block;
    a->length = end - a->offset;
    struct { UInt32 count; AudioBuffer buffers[2]; } stereo = {.count = 2};
    for (int ch = 0; ch < 2; ++ch)
        stereo.buffers[ch] = (AudioBuffer){1, a->length * 4, block->audio_outputs[0].data32[ch] + a->offset};
    AudioTimeStamp time = {.mSampleTime = (double)block->steady_time + a->offset, .mFlags = kAudioTimeStampSampleTimeValid};
    AudioUnitRenderActionFlags flags = 0;
    if (AudioUnitRender(a->unit, &flags, &time, 0, a->length, (AudioBufferList *)&stereo)) return false;
    for (int ch = 0; ch < 2; ++ch) {
        float *out = block->audio_outputs[0].data32[ch] + a->offset;
        AudioBuffer buf = stereo.buffers[ch];
        if (flags & kAudioUnitRenderAction_OutputIsSilence) memset(out, 0, a->length * 4);
        else if (!buf.mData || buf.mDataByteSize < a->length * 4) return false;
        else if (buf.mData != out) memcpy(out, buf.mData, a->length * 4);
    }
    a->offset = end;
    return true;
}

// Split on changes instead of assuming the unit supports scheduled ramps.
static clap_process_status au_process(const clap_plugin_t *p, const clap_process_t *block) {
    struct au_plugin *a = au(p);
    const clap_event_transport_t *t = block->transport;
    const clap_input_events_t *in = block->in_events;
    bool playing = t && (t->flags & CLAP_TRANSPORT_IS_PLAYING);
    a->frame = t ? llround(t->song_pos_seconds * a->rate / CLAP_SECTIME_FACTOR) : block->steady_time;
    a->changed = a->playing != playing || a->frame != a->next_frame;
    a->playing = playing;
    a->next_frame = a->frame + block->frames_count;
    a->block = block;
    a->offset = 0;
    bool ok = true;
    for (uint32_t i = 0; ok && i < in->size(in); ++i) {
        const clap_event_header_t *event = in->get(in, i);
        if (event->time >= block->frames_count || event->time < a->offset) { ok = false; break; }
        if (event->time > a->offset) ok = au_render(a, event->time);
        if (ok) ok = au_event(a, event) == noErr;
    }
    if (ok) ok = au_render(a, block->frames_count);
    a->block = NULL;
    return ok ? CLAP_PROCESS_CONTINUE : CLAP_PROCESS_ERROR;
}

static uint32_t au_audio_count(const clap_plugin_t *p, bool input) { return !input || !au(p)->instrument; }
static bool au_audio_port(const clap_plugin_t *p, uint32_t i, bool input, clap_audio_port_info_t *out) {
    if (i >= au_audio_count(p, input)) return false;
    *out = (clap_audio_port_info_t){.flags = CLAP_AUDIO_PORT_IS_MAIN, .channel_count = 2};
    return true;
}
static uint32_t au_note_count(const clap_plugin_t *p, bool input) { return input && au(p)->midi; }
static bool au_note_port(const clap_plugin_t *p, uint32_t i, bool input, clap_note_port_info_t *out) {
    if (i >= au_note_count(p, input)) return false;
    *out = (clap_note_port_info_t){.supported_dialects = CLAP_NOTE_DIALECT_MIDI,
        .preferred_dialect = CLAP_NOTE_DIALECT_MIDI};
    return true;
}
static uint32_t au_latency(const clap_plugin_t *p) {
    Float64 seconds = 0;
    UInt32 size = sizeof(seconds);
    if (AudioUnitGetProperty(au(p)->unit, kAudioUnitProperty_Latency, kAudioUnitScope_Global, 0, &seconds, &size))
        return 0;
    return seconds > 0 && seconds < 60 ? (uint32_t)llround(seconds * au(p)->rate) : 0;
}

// Bind the property list to the exact type, subtype and manufacturer.
enum { au_state_header = 26 };
static bool au_save(const clap_plugin_t *p, const clap_ostream_t *out) {
    CFPropertyListRef state = NULL;
    UInt32 size = sizeof(state);
    if (AudioUnitGetProperty(au(p)->unit, kAudioUnitProperty_ClassInfo, kAudioUnitScope_Global,
                             0, &state, &size) || !state) return false;
    CFDataRef data = CFPropertyListCreateData(NULL, state, kCFPropertyListBinaryFormat_v1_0, 0, NULL);
    CFRelease(state);
    if (!data) return false;
    CFIndex n = CFDataGetLength(data);
    uint8_t header[au_state_header] = "CICAU002";
    memcpy(header + 8, p->desc->id, 14);
    write_u32_le(header + 22, (uint32_t)n);
    bool ok = n > 0 && n <= stream_max_payload - au_state_header &&
        out->write(out, header, sizeof(header)) == sizeof(header) && out->write(out, CFDataGetBytePtr(data), n) == n;
    CFRelease(data);
    return ok;
}

static bool au_load(const clap_plugin_t *p, const clap_istream_t *in) {
    uint8_t header[au_state_header], extra;
    if (in->read(in, header, sizeof(header)) != sizeof(header) || memcmp(header, "CICAU002", 8) ||
        memcmp(header + 8, p->desc->id, 14)) return false;
    uint32_t n = read_u32_le(header + 22);
    if (!n || n > stream_max_payload - au_state_header) return false;
    CFMutableDataRef data = CFDataCreateMutable(NULL, n);
    if (!data) return false;
    CFDataSetLength(data, n);
    bool ok = in->read(in, CFDataGetMutableBytePtr(data), n) == n && in->read(in, &extra, 1) == 0;
    CFPropertyListRef state = ok ? CFPropertyListCreateWithData(NULL, data, kCFPropertyListImmutable, NULL, NULL) : NULL;
    CFRelease(data);
    if (!state) return false;
    ok = CFGetTypeID(state) == CFDictionaryGetTypeID() &&
        AudioUnitSetProperty(au(p)->unit, kAudioUnitProperty_ClassInfo, kAudioUnitScope_Global, 0, &state, sizeof(state)) == noErr;
    CFRelease(state);
    return ok;
}

static const void *au_extension(const clap_plugin_t *p, const char *id) {
    static const clap_plugin_audio_ports_t audio = {au_audio_count, au_audio_port};
    static const clap_plugin_note_ports_t notes = {au_note_count, au_note_port};
    static const clap_plugin_latency_t latency = {au_latency};
    static const clap_plugin_params_t params = {.count = au_param_count, .get_info = au_info,
        .get_value = au_value, .flush = au_flush};
    static const clap_plugin_state_t state = {au_save, au_load};
    if (!strcmp(id, CLAP_EXT_AUDIO_PORTS)) return &audio;
    if (!strcmp(id, CLAP_EXT_NOTE_PORTS) && au(p)->midi) return &notes;
    if (!strcmp(id, CLAP_EXT_LATENCY)) return &latency;
    if (!strcmp(id, CLAP_EXT_PARAMS) && au(p)->param_count) return &params;
    if (!strcmp(id, CLAP_EXT_STATE)) {
        UInt32 size;
        Boolean writable;
        if (!AudioUnitGetPropertyInfo(au(p)->unit, kAudioUnitProperty_ClassInfo,
            kAudioUnitScope_Global, 0, &size, &writable) && writable) return &state;
    }
    return NULL;
}

static void au_destroy(const clap_plugin_t *p) {
    struct au_plugin *a = au(p);
    if (a->unit) AudioComponentInstanceDispose(a->unit);
    free(a->ids);
    free(a);
}

static const clap_plugin_t *au_create(const clap_plugin_factory_t *factory, const clap_host_t *host, const char *id) {
    (void)factory; (void)host;
    struct au_class *cls = NULL;
    for (uint32_t i = 0; i < au_count; ++i)
        if (!strcmp(id, au_classes[i].id)) { cls = &au_classes[i]; break; }
    if (!cls) return NULL;
    CFStringRef name = CFStringCreateWithCString(NULL, cls->name, kCFStringEncodingUTF8);
    if (!name) return NULL;
    AudioComponent component = AudioComponentRegister(&cls->type, name, cls->version, cls->factory);
    CFRelease(name);
    if (!component) return NULL;
    struct au_plugin *a = calloc(1, sizeof(*a));
    if (!a) return NULL;
    a->plugin = (clap_plugin_t){.desc = &cls->desc, .plugin_data = a, .init = au_yes, .destroy = au_destroy,
        .activate = au_activate, .deactivate = au_deactivate, .start_processing = au_yes, .stop_processing = au_noop,
        .reset = au_reset, .process = au_process, .get_extension = au_extension, .on_main_thread = au_noop};
    if (AudioComponentInstanceNew(component, &a->unit) || !a->unit) {
        au_destroy(&a->plugin);
        return NULL;
    }
    a->instrument = cls->type.componentType == kAudioUnitType_MusicDevice;
    a->midi = a->instrument || cls->type.componentType == kAudioUnitType_MusicEffect;
    UInt32 bytes = 0;
    if (!AudioUnitGetPropertyInfo(a->unit, kAudioUnitProperty_ParameterList, kAudioUnitScope_Global, 0, &bytes, NULL)
        && bytes && bytes <= 4096 * sizeof(*a->ids)) {
        a->ids = malloc(bytes);
        if (a->ids && !AudioUnitGetProperty(a->unit, kAudioUnitProperty_ParameterList, kAudioUnitScope_Global,
                                           0, a->ids, &bytes)) a->param_count = bytes / sizeof(*a->ids);
    }
    return &a->plugin;
}

static uint32_t au_class_count(const clap_plugin_factory_t *f) { (void)f; return au_count; }
static const clap_plugin_descriptor_t *au_descriptor(const clap_plugin_factory_t *f, uint32_t i) {
    (void)f;
    return i < au_count ? &au_classes[i].desc : NULL;
}
static const void *au_factory(const char *id) {
    static const clap_plugin_factory_t factory = {au_class_count, au_descriptor, au_create};
    return !strcmp(id, CLAP_PLUGIN_FACTORY_ID) ? &factory : NULL;
}
static void au_close(void) { free(au_classes); au_classes = NULL; au_count = 0; }
static const clap_plugin_entry_t au_entry = {
    .clap_version = CLAP_VERSION_INIT, .deinit = au_close, .get_factory = au_factory
};

static bool au_string(CFDictionaryRef dict, CFStringRef key, char *out, size_t size) {
    CFStringRef value = CFDictionaryGetValue(dict, key);
    return value && CFGetTypeID(value) == CFStringGetTypeID() &&
        CFStringGetCString(value, out, size, kCFStringEncodingUTF8);
}
static OSType au_code(const char *str) {
    const uint8_t *s = (const uint8_t *)str;
    return ((uint32_t)s[0] << 24) | ((uint32_t)s[1] << 16) | ((uint32_t)s[2] << 8) | s[3];
}

static const clap_plugin_entry_t *au_open(void *library, const char *path) {
    CFURLRef url = CFURLCreateFromFileSystemRepresentation(NULL, (const UInt8 *)path, strlen(path), true);
    if (!url) return NULL;
    CFBundleRef bundle = CFBundleCreate(NULL, url);
    CFRelease(url);
    if (!bundle) return NULL;
    CFArrayRef classes = CFBundleGetValueForInfoDictionaryKey(bundle, CFSTR("AudioComponents"));
    CFIndex count = classes && CFGetTypeID(classes) == CFArrayGetTypeID() ? CFArrayGetCount(classes) : 0;
    if (count > 0 && count <= 2048) au_classes = calloc(count, sizeof(*au_classes));
    for (CFIndex i = 0; au_classes && i < count; ++i) {
        CFDictionaryRef d = CFArrayGetValueAtIndex(classes, i);
        if (CFGetTypeID(d) != CFDictionaryGetTypeID()) continue;
        struct au_class *c = &au_classes[au_count];
        memset(c, 0, sizeof(*c));
        char type[5], sub[5], vendor[5], symbol[256];
        if (!au_string(d, CFSTR("type"), type, 5) || strlen(type) != 4 ||
            !au_string(d, CFSTR("subtype"), sub, 5) || strlen(sub) != 4 ||
            !au_string(d, CFSTR("manufacturer"), vendor, 5) || strlen(vendor) != 4 ||
            !au_string(d, CFSTR("name"), c->name, sizeof(c->name)) ||
            !au_string(d, CFSTR("factoryFunction"), symbol, sizeof(symbol))) continue;
        c->type = (AudioComponentDescription){au_code(type), au_code(sub), au_code(vendor), 0, 0};
        bool synth = c->type.componentType == kAudioUnitType_MusicDevice;
        if (!synth && c->type.componentType != kAudioUnitType_Effect &&
            c->type.componentType != kAudioUnitType_MusicEffect) continue;
        c->factory = module_symbol(library, symbol);
        if (!c->factory) continue;
        snprintf(c->id, sizeof(c->id), "%s.%s.%s", type, sub, vendor);
        const char *colon = strchr(c->name, ':');
        snprintf(c->vendor, sizeof(c->vendor), "%.*s", colon ? (int)(colon - c->name) : 4, colon ? c->name : vendor);
        CFNumberRef version = CFDictionaryGetValue(d, CFSTR("version"));
        if (version && CFGetTypeID(version) == CFNumberGetTypeID())
            CFNumberGetValue(version, kCFNumberSInt32Type, &c->version);
        snprintf(c->version_text, sizeof(c->version_text), "%u", c->version);
        c->features[0] = synth ? "instrument" : "audio-effect";
        c->desc = (clap_plugin_descriptor_t){.clap_version = CLAP_VERSION_INIT, .id = c->id,
            .name = c->name, .vendor = c->vendor, .version = c->version_text, .features = c->features};
        ++au_count;
    }
    CFRelease(bundle);
    if (!au_count) { au_close(); return NULL; }
    return &au_entry;
}
