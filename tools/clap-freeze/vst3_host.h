// Host-side interfaces borrowed by a VST3 component for its lifetime or one
// process() call. The worker owns these objects, including their storage.
#pragma once
#include "include/vst3/vst3_c_api.h"

#define VST_CALL(obj, method, ...) (obj)->lpVtbl->method((obj), ##__VA_ARGS__)
#define VST_QUERY(obj, iface, out) VST_CALL(obj, queryInterface, iface##_iid, (void **)(out))

static uint32_t vst_ref(void *self) {
    (void)self;
    return 1;
}

#define VST_INTERFACE(type) \
    static int32_t type##_query(void *self, const Steinberg_TUID iid, void **out) { \
        if (!memcmp(iid, type##_iid, 16) || !memcmp(iid, Steinberg_FUnknown_iid, 16)) { \
            *out = self; \
            return Steinberg_kResultOk; \
        } \
        *out = NULL; \
        return Steinberg_kNoInterface; \
    }

VST_INTERFACE(Steinberg_Vst_IHostApplication)
VST_INTERFACE(Steinberg_Vst_IComponentHandler)
VST_INTERFACE(Steinberg_IBStream)
VST_INTERFACE(Steinberg_Vst_IEventList)
VST_INTERFACE(Steinberg_Vst_IParamValueQueue)
VST_INTERFACE(Steinberg_Vst_IParameterChanges)

static int32_t vst_host_name(void *self, Steinberg_Vst_String128 name) {
    (void)self;
    const char label[] = "Cicada";
    for (size_t i = 0; i < sizeof(label); ++i)
        name[i] = label[i];
    return Steinberg_kResultOk;
}

static int32_t vst_no_instance(void *self, Steinberg_TUID cid, Steinberg_TUID iid, void **out) {
    (void)self; (void)cid; (void)iid;
    *out = NULL;
    return Steinberg_kNoInterface;
}

static Steinberg_Vst_IHostApplicationVtbl vst_host_methods = {
    Steinberg_Vst_IHostApplication_query, vst_ref, vst_ref, vst_host_name, vst_no_instance
};
static Steinberg_Vst_IHostApplication vst_host = {&vst_host_methods};

// No editor is opened. Host automation goes through IParameterChanges.
static int32_t vst_no_edit(void *self, uint32_t id) {
    (void)self; (void)id;
    return Steinberg_kNotImplemented;
}

static int32_t vst_no_perform(void *self, uint32_t id, double value) {
    (void)value;
    return vst_no_edit(self, id);
}

struct vst_handler {
    Steinberg_Vst_IComponentHandler iface;
    const clap_host_t *host;
    atomic_bool active;
};

static int32_t vst_restart(void *self, int32_t flags) {
    struct vst_handler *handler = self;
    if (atomic_load(&handler->active) &&
        (flags & (Steinberg_Vst_RestartFlags_kReloadComponent |
                  Steinberg_Vst_RestartFlags_kIoChanged |
                  Steinberg_Vst_RestartFlags_kLatencyChanged))) {
        handler->host->request_restart(handler->host);
        return Steinberg_kResultOk;
    }
    return Steinberg_kNotImplemented;
}

static Steinberg_Vst_IComponentHandlerVtbl vst_handler_methods = {
    Steinberg_Vst_IComponentHandler_query, vst_ref, vst_ref,
    vst_no_edit, vst_no_perform, vst_no_edit, vst_restart
};

// A plugin can seek, backpatch lengths, or read the same state twice. Limit
// both offline and live snapshots to the worker's stream payload budget.
enum { vst_state_header = 28, vst_state_limit = stream_max_payload - vst_state_header };
struct vst_stream {
    Steinberg_IBStream iface;
    uint8_t *data;
    int32_t pos, size, capacity;
    bool readonly, failed;
};

static int32_t vst_read(void *self, void *buf, int32_t bytes, int32_t *read) {
    struct vst_stream *s = self;
    if (read) *read = 0;
    if (bytes < 0 || (bytes && !buf)) return Steinberg_kInvalidArgument;
    int32_t n = s->pos < s->size ? s->size - s->pos : 0;
    if (n > bytes) n = bytes;
    if (n) memcpy(buf, s->data + s->pos, n);
    s->pos += n;
    if (read) *read = n;
    return n || !bytes ? Steinberg_kResultOk : Steinberg_kResultFalse;
}

static int32_t vst_write(void *self, void *buf, int32_t bytes, int32_t *written) {
    struct vst_stream *s = self;
    if (written) *written = 0;
    if (s->readonly || bytes < 0 || bytes > vst_state_limit - s->pos || (bytes && !buf)) {
        s->failed = true;
        return Steinberg_kInvalidArgument;
    }
    int32_t end = s->pos + bytes;
    if (end > s->capacity) {
        int32_t capacity = end < 4096 ? 4096 : end * 2;
        if (capacity > vst_state_limit) capacity = vst_state_limit;
        uint8_t *data = realloc(s->data, (size_t)capacity);
        if (!data) {
            s->failed = true;
            return Steinberg_kOutOfMemory;
        }
        s->capacity = capacity;
        s->data = data;
    }
    if (s->pos > s->size) memset(s->data + s->size, 0, s->pos - s->size);
    if (bytes) memcpy(s->data + s->pos, buf, bytes);
    s->pos = end;
    if (end > s->size) s->size = end;
    if (written) *written = bytes;
    return Steinberg_kResultOk;
}

static int32_t vst_seek(void *self, int64_t offset, int32_t mode, int64_t *result) {
    struct vst_stream *s = self;
    if (mode < 0 || mode > 2) return Steinberg_kInvalidArgument;
    int32_t base = mode == 0 ? 0 : mode == 1 ? s->pos : s->size;
    if (offset < -base || offset > vst_state_limit - base) return Steinberg_kInvalidArgument;
    s->pos = base + offset;
    if (result) *result = s->pos;
    return Steinberg_kResultOk;
}

static int32_t vst_tell(void *self, int64_t *result) {
    if (!result) return Steinberg_kInvalidArgument;
    *result = ((struct vst_stream *)self)->pos;
    return Steinberg_kResultOk;
}

static Steinberg_IBStreamVtbl vst_stream_methods = {
    Steinberg_IBStream_query, vst_ref, vst_ref, vst_read, vst_write, vst_seek, vst_tell
};

struct vst_notes {
    Steinberg_Vst_IEventList iface;
    int32_t count;
    struct Steinberg_Vst_Event events[stream_max_events];
};

static int32_t vst_note_count(void *self) {
    return ((struct vst_notes *)self)->count;
}

static int32_t vst_get_note(void *self, int32_t i, struct Steinberg_Vst_Event *out) {
    struct vst_notes *notes = self;
    if (!out || i < 0 || i >= notes->count) return Steinberg_kInvalidArgument;
    *out = notes->events[i];
    return Steinberg_kResultOk;
}

static int32_t vst_no_note(void *self, struct Steinberg_Vst_Event *event) {
    (void)self; (void)event;
    return Steinberg_kNotImplemented;
}

static Steinberg_Vst_IEventListVtbl vst_note_methods = {
    Steinberg_Vst_IEventList_query, vst_ref, vst_ref, vst_note_count, vst_get_note, vst_no_note
};

// One queue per changed parameter. An event block may contain multiple points
// for one ID interleaved with notes and points for other IDs.
struct vst_queue {
    Steinberg_Vst_IParamValueQueue iface;
    uint32_t id;
    int32_t count;
    const clap_event_param_value_t **points;
};

struct vst_changes {
    Steinberg_Vst_IParameterChanges iface;
    int32_t count;
    struct vst_queue queues[stream_max_events];
    const clap_event_param_value_t *points[stream_max_events];
};

static uint32_t vst_queue_id(void *self) { return ((struct vst_queue *)self)->id; }
static int32_t vst_points(void *self) { return ((struct vst_queue *)self)->count; }

static int32_t vst_point(void *self, int32_t i, int32_t *offset, double *value) {
    struct vst_queue *q = self;
    if (i < 0 || i >= q->count || !offset || !value) return Steinberg_kInvalidArgument;
    *offset = q->points[i]->header.time;
    *value = q->points[i]->value;
    return Steinberg_kResultOk;
}

static int32_t vst_no_point(void *self, int32_t offset, double value, int32_t *index) {
    (void)self; (void)offset; (void)value; (void)index;
    return Steinberg_kNotImplemented;
}

static Steinberg_Vst_IParamValueQueueVtbl vst_queue_methods = {
    Steinberg_Vst_IParamValueQueue_query, vst_ref, vst_ref,
    vst_queue_id, vst_points, vst_point, vst_no_point
};

static int32_t vst_change_count(void *self) { return ((struct vst_changes *)self)->count; }

static Steinberg_Vst_IParamValueQueue *vst_get_queue(void *self, int32_t i) {
    struct vst_changes *changes = self;
    return i >= 0 && i < changes->count ? &changes->queues[i].iface : NULL;
}

static Steinberg_Vst_IParamValueQueue *vst_no_queue(void *self, const uint32_t *id, int32_t *index) {
    (void)self; (void)id; (void)index;
    return NULL;
}

static Steinberg_Vst_IParameterChangesVtbl vst_changes_methods = {
    Steinberg_Vst_IParameterChanges_query, vst_ref, vst_ref,
    vst_change_count, vst_get_queue, vst_no_queue
};

static bool vst_translate(struct vst_notes *notes, struct vst_changes *changes,
                          const clap_input_events_t *in) {
    notes->count = changes->count = 0;
    const uint32_t n = in->size(in);
    if (n > stream_max_events) return false;
    uint32_t nparams = 0;
    // Index parameter queues first so their points can be stored contiguously.
    uint16_t indices[stream_max_events];
    for (uint32_t i = 0; i < n; ++i) {
        const clap_event_header_t *e = in->get(in, i);
        if (e->type == CLAP_EVENT_PARAM_VALUE) {
            const clap_event_param_value_t *p = (const clap_event_param_value_t *)e;
            int32_t j = 0;
            while (j < changes->count && changes->queues[j].id != p->param_id) ++j;
            if (j == changes->count) {
                changes->queues[j] = (struct vst_queue){.iface = {&vst_queue_methods}, .id = p->param_id};
                ++changes->count;
            }
            ++changes->queues[j].count;
            indices[nparams++] = j;
        } else if (e->type == CLAP_EVENT_NOTE_ON || e->type == CLAP_EVENT_NOTE_OFF) {
            const clap_event_note_t *note = (const clap_event_note_t *)e;
            struct Steinberg_Vst_Event *event = &notes->events[notes->count++];
            *event = (struct Steinberg_Vst_Event){.sampleOffset = e->time};
            if (e->type == CLAP_EVENT_NOTE_ON) {
                event->type = Steinberg_Vst_Event_EventTypes_kNoteOnEvent;
                event->Steinberg_Vst_Event_noteOn = (struct Steinberg_Vst_NoteOnEvent){
                    .channel = note->channel, .pitch = note->key, .velocity = note->velocity, .noteId = note->note_id
                };
            } else {
                event->type = Steinberg_Vst_Event_EventTypes_kNoteOffEvent;
                event->Steinberg_Vst_Event_noteOff = (struct Steinberg_Vst_NoteOffEvent){
                    .channel = note->channel, .pitch = note->key, .velocity = note->velocity, .noteId = note->note_id
                };
            }
        }
    }
    if (!nparams) return true;
    int32_t offset = 0;
    for (int32_t j = 0; j < changes->count; ++j) {
        struct vst_queue *q = &changes->queues[j];
        q->points = changes->points + offset;
        offset += q->count;
        q->count = 0;
    }
    uint32_t k = 0;
    for (uint32_t i = 0; i < n; ++i) {
        const clap_event_header_t *e = in->get(in, i);
        if (e->type != CLAP_EVENT_PARAM_VALUE) continue;
        struct vst_queue *q = &changes->queues[indices[k++]];
        q->points[q->count++] = (const clap_event_param_value_t *)e;
    }
    return true;
}

// A processor may publish meters and parameter feedback on every block.
// Retain the last value per ID for the controller, with no audio-thread allocation.
struct vst_feedback_queue {
    struct vst_queue queue;
    const clap_event_param_value_t *point;
    clap_event_param_value_t value;
};

struct vst_feedback {
    Steinberg_Vst_IParameterChanges iface;
    int32_t count;
    struct vst_feedback_queue queues[stream_max_events];
};

static int32_t vst_feedback_point(void *self, int32_t offset, double value, int32_t *index) {
    struct vst_feedback_queue *q = self;
    if (offset < 0 || !isfinite(value)) return Steinberg_kInvalidArgument;
    q->value.header.time = offset;
    q->value.value = value;
    q->queue.count = 1;
    if (index) *index = 0;
    return Steinberg_kResultOk;
}

static Steinberg_Vst_IParamValueQueueVtbl vst_feedback_queue_methods = {
    Steinberg_Vst_IParamValueQueue_query, vst_ref, vst_ref,
    vst_queue_id, vst_points, vst_point, vst_feedback_point
};

static int32_t vst_feedback_count(void *self) { return ((struct vst_feedback *)self)->count; }

static Steinberg_Vst_IParamValueQueue *vst_feedback_get(void *self, int32_t i) {
    struct vst_feedback *fb = self;
    return i >= 0 && i < fb->count ? &fb->queues[i].queue.iface : NULL;
}

static Steinberg_Vst_IParamValueQueue *vst_feedback_add(void *self, const uint32_t *id, int32_t *index) {
    struct vst_feedback *fb = self;
    if (!id) return NULL;
    int32_t i = 0;
    while (i < fb->count && fb->queues[i].queue.id != *id) ++i;
    if (i == stream_max_events) return NULL;
    if (i == fb->count) {
        struct vst_feedback_queue *q = &fb->queues[fb->count++];
        q->point = &q->value;
        q->queue = (struct vst_queue){.iface = {&vst_feedback_queue_methods}, .id = *id, .points = &q->point};
    }
    if (index) *index = i;
    return &fb->queues[i].queue.iface;
}

static Steinberg_Vst_IParameterChangesVtbl vst_feedback_methods = {
    Steinberg_Vst_IParameterChanges_query, vst_ref, vst_ref,
    vst_feedback_count, vst_feedback_get, vst_feedback_add
};
