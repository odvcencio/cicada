// All host paths and protocol strings are UTF-8, even with a Windows worker.
#pragma once
#ifdef _WIN32
#define WIN32_LEAN_AND_MEAN
#define NOMINMAX
#include <windows.h>
#include <shellapi.h>
#include <io.h>
#include <fcntl.h>

static wchar_t *wide_path(const char *path) {
    int n = MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, path, -1, NULL, 0);
    if (!n) return NULL;
    wchar_t *w = malloc((size_t)n * sizeof(*w));
    if (w) MultiByteToWideChar(CP_UTF8, MB_ERR_INVALID_CHARS, path, -1, w, n);
    return w;
}

static FILE *open_file(const char *path, const char *mode) {
    wchar_t *w = wide_path(path);
    if (!w) return NULL;
    FILE *f = _wfopen(w, mode[0] == 'w' ? L"wb" : L"rb");
    free(w);
    return f;
}

static char load_message[128];
static void *open_module(const char *path) {
    wchar_t *w = wide_path(path);
    HMODULE module = w ? LoadLibraryExW(w, NULL, LOAD_LIBRARY_SEARCH_DLL_LOAD_DIR |
                                                  LOAD_LIBRARY_SEARCH_DEFAULT_DIRS) : NULL;
    if (!module)
        snprintf(load_message, sizeof(load_message), "Windows could not load the plugin (error %lu)", GetLastError());
    free(w);
    return module;
}
static const char *module_error(void) { return load_message; }
static void close_module(void *module) { FreeLibrary(module); }
static void *module_symbol(void *module, const char *name) { return (void *)GetProcAddress(module, name); }

static int worker_main_entry(int argc, char **argv);
int main(void) {
    // The stream protocol contains arbitrary bytes, including CR/LF and ^Z.
    if (_setmode(_fileno(stdin), _O_BINARY) < 0 || _setmode(_fileno(stdout), _O_BINARY) < 0) return 1;
    int argc = 0;
    wchar_t **wide = CommandLineToArgvW(GetCommandLineW(), &argc);
    if (!wide) return 1;
    char **argv = calloc((size_t)argc + 1, sizeof(*argv));
    int status = 1;
    if (argv) {
        for (int i = 0; i < argc; ++i) {
            int n = WideCharToMultiByte(CP_UTF8, 0, wide[i], -1, NULL, 0, NULL, NULL);
            if (!n || !(argv[i] = malloc(n))) goto done;
            WideCharToMultiByte(CP_UTF8, 0, wide[i], -1, argv[i], n, NULL, NULL);
        }
        status = worker_main_entry(argc, argv);
done:
        for (int i = 0; i < argc; ++i) free(argv[i]);
        free(argv);
    }
    LocalFree(wide);
    return status;
}
#else
#include <dlfcn.h>
#define open_file fopen
static void *open_module(const char *path) { return dlopen(path, RTLD_NOW | RTLD_LOCAL); }
#define close_module dlclose
#define module_error dlerror
#define module_symbol dlsym
#endif

#ifdef __APPLE__
#include <CoreFoundation/CoreFoundation.h>
// A CLAP entry gets the bundle path. A VST3 entry gets a CFBundleRef.
// The library itself is always the exact executable hashed by the host.
static char *mac_bundle_path(const char *path) {
    const char *suffix = strrchr(path, '/');
    const char marker[] = "/Contents/MacOS";
    size_t len = suffix ? (size_t)(suffix - path) : 0;
    if (len <= sizeof(marker)-1 || memcmp(suffix - (sizeof(marker)-1), marker, sizeof(marker)-1))
        return NULL;
    return strndup(path, len - (sizeof(marker)-1));
}
#endif
