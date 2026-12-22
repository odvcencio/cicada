// Two audio classes and a non-audio class in a VST3 module. The worker
// creates one instance at a time. Use a separate controller value to catch
// hosts that set the UI without delivering the processor's parameter queue.
#include "../include/vst3/vst3_c_api.h"
#include <stdbool.h>
#include <stdlib.h>
#include <stdio.h>
#include <string.h>

#define call(obj, method, ...) (obj)->lpVtbl->method((obj), ##__VA_ARGS__)
static bool entered, active, instrument;
static double gain, display;
static float voice;
static int32_t note_id;
static Steinberg_Vst_IComponent component;
static Steinberg_Vst_IEditController controller;
static Steinberg_Vst_IAudioProcessor processor;
static Steinberg_IPluginFactory2 factory;

#if defined(_WIN32)
#define EXPORT __declspec(dllexport)
EXPORT bool InitDll(void) { return entered = true; }
EXPORT bool ExitDll(void) { entered = false; return true; }
#else
#define EXPORT
#ifdef __APPLE__
#define ModuleEntry bundleEntry
#define ModuleExit bundleExit
#endif
bool ModuleEntry(void *module) { return entered = module != NULL; }
bool ModuleExit(void) { entered = false; return true; }
#endif

static int32_t query(void *self, const Steinberg_TUID iid, void **out) {
    *out = NULL;
    if (self == &factory && !memcmp(iid, Steinberg_IPluginFactory2_iid, 16)) *out = &factory;
    if (self == &component && !memcmp(iid, Steinberg_Vst_IAudioProcessor_iid, 16)) *out = &processor;
    if (self == &component && !memcmp(iid, Steinberg_Vst_IEditController_iid, 16)) *out = &controller;
    return *out ? Steinberg_kResultOk : Steinberg_kNoInterface;
}

static uint32_t ref(void *self) { (void)self; return 1; }
static int32_t init(void *self, Steinberg_FUnknown *host) {
    (void)self;
    Steinberg_Vst_IHostApplication *app = NULL;
    if (call(host, queryInterface, Steinberg_Vst_IHostApplication_iid, (void **)&app)) return 1;
    Steinberg_Vst_String128 name;
    call(app, getName, name);
    call(app, release);
    gain = display = 0.5;
    voice = 0;
    return name[0] != 'C';
}
static int32_t terminate(void *self) { (void)self; return 0; }
static int32_t buses(void *self, int32_t type, int32_t dir) {
    (void)self;
    return type == Steinberg_Vst_MediaTypes_kAudio ? (dir || !instrument) : (!dir && instrument);
}
static int32_t bus_info(void *self, int32_t type, int32_t dir, int32_t i, struct Steinberg_Vst_BusInfo *bus) {
    (void)self; (void)type; (void)dir; (void)i;
    bus->channelCount = instrument ? 1 : 2;
    return 0;
}
static int32_t activate(void *self, int32_t type, int32_t dir, int32_t i, uint8_t yes) {
    (void)self; (void)type; (void)dir; (void)i; (void)yes;
    return 0;
}
static int32_t set_active(void *self, uint8_t yes) { (void)self; active = yes; return 0; }
static int32_t state(void *self, Steinberg_IBStream *s) {
    (void)self;
    return call(s, write, &gain, sizeof(gain), NULL);
}
static int32_t restore(void *self, Steinberg_IBStream *s) {
    return call(s, read, self == &component ? &gain : &display, sizeof(gain), NULL);
}
static int32_t params(void *self) { (void)self; return 1; }
static int32_t param_info(void *self, int32_t index, struct Steinberg_Vst_ParameterInfo *info) {
    (void)self;
    if (index) return 1;
    *info = (struct Steinberg_Vst_ParameterInfo){.id=17, .title={'G','a','i','n'},
        .defaultNormalizedValue=0.5, .flags=Steinberg_Vst_ParameterInfo_ParameterFlags_kCanAutomate};
    return 0;
}
static int32_t param_text(void *self, uint32_t id, double val, Steinberg_Vst_String128 text) {
    (void)self; (void)id; (void)val;
    text[0] = 0x2212; text[1] = '6'; text[2] = 0;
    return 0;
}
static double value(void *self, uint32_t id) { (void)self; (void)id; return display; }
static int32_t edit(void *self, uint32_t id, double val) { (void)self; (void)id; display = val; return 0; }
static int32_t handler(void *self, Steinberg_Vst_IComponentHandler *h) { (void)self; (void)h; return 0; }
static int32_t samples(void *self, int32_t size) { (void)self; return size != 0; }
static uint32_t latency(void *self) { (void)self; return 0; }
static int32_t setup(void *self, struct Steinberg_Vst_ProcessSetup *s) {
    (void)self;
    return s->sampleRate != 48000 || s->maxSamplesPerBlock < 1;
}
static int32_t processing(void *self, uint8_t yes) { (void)self; return yes && !active; }
static int32_t process(void *self, struct Steinberg_Vst_ProcessData *d) {
    (void)self;
    if (!active || !d->outputParameterChanges || !d->processContext || !d->inputEvents) return 1;
    const char *trace = getenv("CICADA_TEST_CLOCK_TRACE");
    if (trace) {
        struct Steinberg_Vst_ProcessContext *t = d->processContext;
        unsigned required = Steinberg_Vst_ProcessContext_StatesAndFlags_kTempoValid |
            Steinberg_Vst_ProcessContext_StatesAndFlags_kTimeSigValid |
            Steinberg_Vst_ProcessContext_StatesAndFlags_kProjectTimeMusicValid |
            Steinberg_Vst_ProcessContext_StatesAndFlags_kBarPositionValid |
            Steinberg_Vst_ProcessContext_StatesAndFlags_kPlaying;
        if ((t->state & required) != required) return 1;
        FILE *f = fopen(trace, "a");
        if (!f) return 1;
        fprintf(f, "vst3 %lld %.5f %.5f %.3f %d/%d %.3f %.3f %d\n",
                (long long)t->projectTimeSamples, t->projectTimeMusic, t->barPositionMusic,
                t->tempo, t->timeSigNumerator, t->timeSigDenominator, t->cycleStartMusic, t->cycleEndMusic,
                !!(t->state & Steinberg_Vst_ProcessContext_StatesAndFlags_kCycleActive));
        fclose(f);
    }
    Steinberg_Vst_IParameterChanges *changes = d->inputParameterChanges;
    Steinberg_Vst_IParamValueQueue *q = call(changes, getParameterData, 0);
    int32_t point = 0, event = 0;
    for (int i = 0; i < d->numSamples; ++i) {
        while (q && point < call(q, getPointCount)) {
            int32_t at;
            double value;
            if (call(q, getPoint, point, &at, &value) || call(q, getParameterId) != 17) return 1;
            if (at > i) break;
            gain = value;
            ++point;
        }
        while (event < call(d->inputEvents, getEventCount)) {
            struct Steinberg_Vst_Event e;
            if (call(d->inputEvents, getEvent, event, &e)) return 1;
            if (e.sampleOffset > i) break;
            if (e.type == Steinberg_Vst_Event_EventTypes_kNoteOnEvent) {
                note_id = e.Steinberg_Vst_Event_noteOn.noteId;
                voice = e.Steinberg_Vst_Event_noteOn.velocity;
            } else if (e.Steinberg_Vst_Event_noteOff.noteId == note_id) {
                voice = 0;
            }
            ++event;
        }
        for (int c = 0; c < d->outputs[0].numChannels; ++c) {
            float in = instrument ? voice : d->inputs[0].Steinberg_Vst_AudioBusBuffers_channelBuffers32[c][i];
            d->outputs[0].Steinberg_Vst_AudioBusBuffers_channelBuffers32[c][i] = in * gain;
        }
    }
    return 0;
}
static Steinberg_Vst_IComponentVtbl cv = {
    .queryInterface=query, .addRef=ref, .release=ref, .initialize=init, .terminate=terminate,
    .getBusCount=buses, .getBusInfo=bus_info, .activateBus=activate, .setActive=set_active,
    .setState=restore, .getState=state
};
static Steinberg_Vst_IAudioProcessorVtbl pv = {
    .queryInterface=query, .addRef=ref, .release=ref, .canProcessSampleSize=samples,
    .getLatencySamples=latency, .setupProcessing=setup, .setProcessing=processing, .process=process
};
static Steinberg_Vst_IEditControllerVtbl ev = {
    .queryInterface=query, .addRef=ref, .release=ref, .setComponentState=restore,
    .getParameterCount=params, .getParameterInfo=param_info, .getParamStringByValue=param_text,
    .getParamNormalized=value, .setParamNormalized=edit, .setComponentHandler=handler
};
static int32_t info(void *self, struct Steinberg_PFactoryInfo *out) {
    (void)self;
    strcpy(out->vendor, "Cicada");
    return 0;
}
static int32_t count(void *self) { (void)self; return 3; }
static int32_t describe(void *self, int32_t i, struct Steinberg_PClassInfo2 *out) {
    (void)self;
    memset(out->cid, i+1, 16);
    strcpy(out->name, i == 0 ? "Mono synth" : "Stereo gain");
    strcpy(out->category, i == 2 ? "Component Controller Class" : "Audio Module Class");
    strcpy(out->subCategories, i == 0 ? "Instrument|Synth" : "Fx");
    return 0;
}
static int32_t create(void *self, const char *cid, const char *iid, void **out) {
    (void)self;
    if (memcmp(iid, Steinberg_Vst_IComponent_iid, 16) || (*cid != 1 && *cid != 2)) return 1;
    instrument = *cid == 1;
    component.lpVtbl = &cv;
    controller.lpVtbl = &ev;
    processor.lpVtbl = &pv;
    *out = &component;
    return 0;
}
static Steinberg_IPluginFactory2Vtbl fv = {
    .queryInterface=query, .addRef=ref, .release=ref, .getFactoryInfo=info, .countClasses=count,
    .getClassInfo2=describe, .createInstance=create
};
EXPORT Steinberg_IPluginFactory *GetPluginFactory(void) {
    factory.lpVtbl = &fv;
    return entered ? (Steinberg_IPluginFactory *)&factory : NULL;
}
