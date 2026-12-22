// Shared by offline instruments, offline effects and live stream blocks.
// The byte layout matches claphost.Transport.Encode.
enum { transport_bytes = 76, max_bars = 8192 };
static uint32_t read_u32_le(const uint8_t *p);
static double read_f64_le(const uint8_t *p);

static uint64_t marker_frame(const uint8_t *p) {
    return read_u32_le(p) | ((uint64_t)read_u32_le(p + 4) << 32);
}

static bool valid_marker(const uint8_t *p) {
    uint32_t meter = read_u32_le(p + 36);
    uint32_t num = meter & 0xffff, denom = meter >> 16;
    double tempo = read_f64_le(p + 24);
    for (int i = 8; i <= 48; i += 8) {
        if (i == 32) continue;
        double v = read_f64_le(p + i);
        if (!(v >= 0 && v < 4e9)) return false;
    }
    return tempo >= 20 && tempo <= 300 && num && num <= 32 &&
           (denom == 2 || denom == 4 || denom == 8 || denom == 16) &&
           marker_frame(p) < (1ULL << 48) && marker_frame(p + 56) < (1ULL << 48) &&
           marker_frame(p + 64) < (1ULL << 48);
}

static void decode_transport(const uint8_t *p, uint64_t frame, uint32_t rate, clap_event_transport_t *out) {
    uint32_t meter = read_u32_le(p + 36);
    double tempo = read_f64_le(p + 24);
    double beat = read_f64_le(p + 8) + (frame - marker_frame(p)) * tempo / (60.0 * rate);
    *out = (clap_event_transport_t){
        .header = {.size = sizeof(*out), .space_id = CLAP_CORE_EVENT_SPACE_ID, .type = CLAP_EVENT_TRANSPORT},
        .flags = CLAP_TRANSPORT_HAS_TEMPO | CLAP_TRANSPORT_HAS_BEATS_TIMELINE |
                 CLAP_TRANSPORT_HAS_SECONDS_TIMELINE | CLAP_TRANSPORT_HAS_TIME_SIGNATURE,
        .tempo = tempo, .tsig_num = (uint16_t)meter, .tsig_denom = (uint16_t)(meter >> 16),
        .bar_number = (int32_t)read_u32_le(p + 32),
        .bar_start = llround(read_f64_le(p + 16) * CLAP_BEATTIME_FACTOR),
        .song_pos_beats = llround(beat * CLAP_BEATTIME_FACTOR),
        .song_pos_seconds = llround((double)frame * CLAP_SECTIME_FACTOR / rate),
    };
    if (read_u32_le(p + 72)) out->flags |= CLAP_TRANSPORT_IS_PLAYING;
    double start = read_f64_le(p + 40), end = read_f64_le(p + 48);
    if (end > start) {
        out->flags |= CLAP_TRANSPORT_IS_LOOP_ACTIVE;
        out->loop_start_beats = llround(start * CLAP_BEATTIME_FACTOR);
        out->loop_end_beats = llround(end * CLAP_BEATTIME_FACTOR);
        out->loop_start_seconds = llround((double)marker_frame(p + 56) * CLAP_SECTIME_FACTOR / rate);
        out->loop_end_seconds = llround((double)marker_frame(p + 64) * CLAP_SECTIME_FACTOR / rate);
    }
}

// A worker renders one file. At the shortest supported meter (1/16 at
// 300 BPM), five minutes plus tail and latency need at most 7200 bar markers.
static uint8_t bar_markers[max_bars][transport_bytes];
static size_t bar_count, current_bar;
static bool load_transport(const char *path) {
    FILE *f = open_file(path, "rb");
    if (!f) return false;
    char magic[8];
    bool ok = fread(magic, 1, 8, f) == 8 && memcmp(magic, "CICTIME1", 8) == 0;
    while (ok && bar_count < max_bars) {
        uint8_t *row = bar_markers[bar_count];
        size_t n = fread(row, 1, transport_bytes, f);
        if (!n) break;
        ok = n == transport_bytes && valid_marker(row) &&
             (bar_count ? marker_frame(row) > marker_frame(bar_markers[bar_count-1]) : !marker_frame(row));
        ++bar_count;
    }
    ok = ok && bar_count && feof(f) && !ferror(f);
    fclose(f);
    return ok;
}

// A block cannot straddle a change of tempo or meter.
static const clap_event_transport_t *offline_transport(uint64_t frame, uint32_t rate, uint32_t *frames,
                                                        clap_event_transport_t *out) {
    if (!bar_count) return NULL;
    if (current_bar + 1 < bar_count && marker_frame(bar_markers[current_bar+1]) == frame)
        ++current_bar;
    if (current_bar + 1 < bar_count) {
        uint64_t until = marker_frame(bar_markers[current_bar+1]) - frame;
        if (until < *frames) *frames = (uint32_t)until;
    }
    decode_transport(bar_markers[current_bar], frame, rate, out);
    return out;
}
