// Each worker owns a single plugin. Validate a complete replacement on its
// control thread. A bad edit must leave the previous curves playing.
enum { lane_limit = 8, point_limit = 128, automation_capacity = 4096, ramp_stride = 32 };
struct automation_point { double beat, value; };
struct automation_lane {
    clap_id id;
    void *cookie;
    bool hold;
    uint32_t count;
    struct automation_point points[point_limit];
};
struct automation_set {
    uint32_t count;
    struct automation_lane lanes[lane_limit];
};
static struct automation_set automation;
static const char *automation_file;

static bool read_automation(const clap_plugin_t *plugin, const uint8_t *p, size_t len) {
    if (len < 4 || !plugin) return false;
    struct automation_set next = {.count = read_u32_le(p)};
    if (next.count > lane_limit) return false;
    const clap_plugin_params_t *params = plugin->get_extension(plugin, CLAP_EXT_PARAMS);
    if (next.count && (!params || !params->count || !params->get_info)) return false;
    p += 4;
    len -= 4;
    for (uint32_t i = 0; i < next.count; ++i) {
        if (len < 12) return false;
        struct automation_lane *l = &next.lanes[i];
        l->id = read_u32_le(p);
        l->hold = read_u32_le(p + 4) == 1;
        l->count = read_u32_le(p + 8);
        if (read_u32_le(p + 4) > 1 || !l->count || l->count > point_limit || len < 12 + 16*l->count) return false;
        for (uint32_t j = 0; j < i; ++j)
            if (next.lanes[j].id == l->id) return false;
        p += 12;
        len -= 12 + 16*l->count;
        clap_param_info_t info = {0};
        uint32_t n = params->count(plugin);
        bool found = false;
        for (uint32_t j = 0; j < n && j < 4096; ++j) {
            if (params->get_info(plugin, j, &info) && info.id == l->id) { found = true; break; }
        }
        if (!found || !(info.flags & CLAP_PARAM_IS_AUTOMATABLE) ||
            (info.flags & (CLAP_PARAM_IS_READONLY | CLAP_PARAM_IS_HIDDEN))) return false;
        bool stepped = (info.flags & CLAP_PARAM_IS_STEPPED) != 0;
        if (stepped && !l->hold) return false;
        l->cookie = info.cookie;
        for (uint32_t j = 0; j < l->count; ++j, p += 16) {
            double b = read_f64_le(p), v = read_f64_le(p+8);
            if (!isfinite(b) || b > 1e7 || (j ? b <= l->points[j-1].beat : b != 0) ||
                !isfinite(v) || !(v >= info.min_value && v <= info.max_value) ||
                (stepped && trunc(v) != v)) return false;
            l->points[j] = (struct automation_point){b, v};
        }
    }
    if (len) return false;
    automation = next;
    return true;
}

static bool load_automation(const clap_plugin_t *plugin) {
    if (!automation_file) return true;
    FILE *f = open_file(automation_file, "rb");
    if (!f) return false;
    uint8_t data[4 + lane_limit * (12 + 16 * point_limit) + 1];
    size_t len = fread(data, 1, sizeof(data), f);
    bool ok = feof(f) && !ferror(f) && read_automation(plugin, data, len);
    fclose(f);
    return ok;
}

// The translated VST3 parameter queues retain these event pointers until
// on_main_thread, after process returns. Keep them alive across both calls.
static struct {
    uint32_t count;
    clap_event_param_value_t values[automation_capacity];
    const clap_event_header_t *ordered[automation_capacity];
} automated;

static uint32_t CLAP_ABI automated_count(const clap_input_events_t *in) {
    (void)in;
    return automated.count;
}
static const clap_event_header_t *CLAP_ABI automated_at(const clap_input_events_t *in, uint32_t index) {
    (void)in;
    return index < automated.count ? automated.ordered[index] : NULL;
}

static bool owns_value(const clap_event_header_t *e) {
    if (e->type != CLAP_EVENT_PARAM_VALUE) return false;
    clap_id id = ((const clap_event_param_value_t *)e)->param_id;
    for (uint32_t i = 0; i < automation.count; ++i)
        if (automation.lanes[i].id == id) return true;
    return false;
}

// Use the same evaluator during preview and freeze. Reposition from the
// transport on every block, including seeks, missed blocks and loop wraps.
static clap_process_status process_automated(const clap_plugin_t *plugin, clap_process_t *block, uint32_t rate) {
    if (!automation.count || !block->transport) return plugin->process(plugin, block);
    const clap_input_events_t *in = block->in_events;
    uint32_t n = in->size(in), next = 0, used = 0;
    if (n > automation_capacity) return CLAP_PROCESS_ERROR;
    const double start = (double)block->transport->song_pos_beats / CLAP_BEATTIME_FACTOR;
    const double step = block->transport->tempo / (60.0 * rate);
    uint32_t cursor[lane_limit] = {0};
    automated.count = 0;
    for (uint32_t frame = 0; frame < block->frames_count; ++frame) {
        // Allow for rounding to CLAP's fixed-point quarter notes.
        const double beat = start + step * frame;
        for (uint32_t i = 0; i < automation.count; ++i) {
            const struct automation_lane *lane = &automation.lanes[i];
            uint32_t j = cursor[i];
            while (j + 1 < lane->count && lane->points[j+1].beat <= beat + 1e-9) ++j;
            bool boundary = j != cursor[i];
            cursor[i] = j;
            const struct automation_point *a = &lane->points[j];
            const struct automation_point *b = j + 1 < lane->count ? a + 1 : NULL;
            // A point just before a step prevents a VST3 plugin from
            // interpolating all the way from the previous breakpoint.
            bool before = b && b->beat <= beat + step + 1e-9;
            bool ramp = !lane->hold && b && (frame % ramp_stride == 0 || frame+1 == block->frames_count);
            if (frame && !boundary && !before && !ramp) continue;
            // Never displace notes (especially releases) in a full block.
            if (automated.count + (n-next) >= automation_capacity) continue;
            double value = a->value;
            if (!lane->hold && b && beat > a->beat)
                value += (b->value - a->value) * ((beat - a->beat) / (b->beat - a->beat));
            clap_event_param_value_t *ev = &automated.values[used++];
            *ev = (clap_event_param_value_t){
                .header = {.size = sizeof(*ev), .time = frame, .space_id = CLAP_CORE_EVENT_SPACE_ID,
                           .type = CLAP_EVENT_PARAM_VALUE},
                .param_id = lane->id, .cookie = lane->cookie, .note_id = -1, .port_index = -1,
                .channel = -1, .key = -1, .value = value,
            };
            automated.ordered[automated.count++] = &ev->header;
        }
        while (next < n) {
            const clap_event_header_t *ev = in->get(in, next);
            if (ev->time > frame) break;
            if (!owns_value(ev)) automated.ordered[automated.count++] = ev;
            ++next;
        }
    }
    clap_input_events_t merged = {.size = automated_count, .get = automated_at};
    block->in_events = &merged;
    return plugin->process(plugin, block);
}
