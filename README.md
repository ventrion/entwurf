# Entwurf

Entwurf is a native Go desktop studio for designing desktop applications with a chat agent. Nativane renders the studio and every design. Dachs runs the agent, streams its responses and calls the studio’s design tools.

## Start Entwurf

You need Go 1.27 or later, a C compiler and the Nativane native library for your platform. Linux previews use GTK 4.14 or later, Bubblewrap, util-linux (`prlimit`), Xvfb, Xephyr, xdotool and ImageMagick. An X11 session, including XWayland on a Wayland desktop, can display live windows. Openbox is optional and supplies window decorations inside a live preview. The macOS launch script uses AppKit and supports compile-only workflows. Isolated previews currently run on Linux.

With the [Nativane repository](https://github.com/ventrion/nativane) next to Entwurf, or with `NATIVANE_DIR` set to its checkout, run:

```sh
make bootstrap
make run
```

`make bootstrap` checks the toolchain and sandbox and builds the library from the checkout if needed. Rust and the GTK development package are required for that build. You can also set `ENTWURF_NATIVE_LIB` to the absolute path of a compatible prebuilt `libnativane_ffi.so`. The Go modules pin Nativane bindings v0.2.0 and Dachs v0.1.2. An enclosing Go workspace can use local checkouts of both modules. The Cloud workspace includes their source and the development tools.

The studio saves a workspace under `$XDG_CONFIG_HOME/entwurf` or `~/.config/entwurf`. Set `ENTWURF_DATA_DIR` or pass `-data-dir` to `./scripts/dev run` to use a different location. Keep a backup of this folder to retain revision sources, project conversations and saved screenshots.

## Design workflow

1. Open a project or create one with **Projects**, then choose the target in the **Views** bar.
2. Enter a brief in the **Agent** sidebar. In **Offline demo**, **Load dashboard brief** fills in the example that creates a project table, decision queue and project explorer. You can also ask for a two-pane file browser. The demo uses deterministic fixtures and requires no credentials.
3. Watch native snapshots appear as builds finish. **Compare** shows each design at the same scale. **Open live** starts the selected revision in an independent desktop window where you can operate its controls.
4. Choose a revision on the left before asking for refinements. Use **Copy revision ID** to reference another revision explicitly. **Edit Go** opens the actual source. **Build only** saves compiler feedback without opening a preview. Both build actions create a revision and preserve the last working preview if a later compile or render fails.
5. Use **Export Go** to create a standalone module from a compiled revision. The export can run with Go and Nativane without Entwurf or an LLM key.

The first prompt becomes the original project brief. **Brief & notes** holds that brief and the saved assumptions and decisions. **History** searches the project transcript. Every project starts with an empty conversation. The agent keeps a bounded working context and can search the full current project archive and look up original messages, decisions and source on demand.

## Model profiles

Open **Agent settings** to create a profile. Choose a provider, enter its model ID and actual context window, and optionally set an API base URL or the name of the environment variable holding the API key. Use **Save & use** to select the profile for the current project. Switch among saved profiles in the sidebar.

| Provider | API | Default key variable |
| --- | --- | --- |
| OpenAI | Responses | `OPENAI_API_KEY` |
| Anthropic | Messages | `ANTHROPIC_API_KEY` |
| Google Gemini | Gemini API | `GEMINI_API_KEY` |
| OpenAI-compatible | Chat Completions | Configurable, or blank for a local endpoint without authentication |

Choose a model that supports function calling. Compatible endpoints need the API base path, such as `http://127.0.0.1:11434/v1` for a local Ollama server. Set key variables before launching Entwurf. Profiles store variable names. Preview processes receive none of those credentials. The context guard reserves response space, trims recent context on demand, and handles provider context rejections with shorter requests. The configured window must match the model and endpoint limits.

## Agent feedback and runtime status

**Runtime status** in the top bar and `make status` report the platform, local SDK, isolated display and inspector. The check creates no project or revision. Revision results distinguish source and compiler errors, missing build tools, successful builds with unavailable previews, and preview startup or capture failures. Previously saved sources remain available to build again.

The chat agent can check runtime health, compile draft or saved source without creating a revision, and look up exact declarations from the local Nativane Go binding. For a rendered revision, it can read the component tree, diagnostics and runtime log, and see a screenshot with an image-capable model. It can also run a short sequence of actions against a fresh isolated copy and confirm expected text in the final component tree. Widget actions require the inspection-enabled library and CLI.

The compiler uses the local SDK with module downloads disabled. Builds use Linux namespace isolation when available. Compiler-only hosts compile a single Go source file with the SDK and skip execution. Use `ENTWURF_BINDINGS` and `ENTWURF_NATIVE_LIB` to point a packaged build at the matching local binding and native library.

## Development checks

```sh
make doctor
make build
make status
make test
make lint
make test-ui
```

The native interaction test uses jq, Xauth and Nativane’s inspection CLI. Build the latter from the Nativane checkout with `cargo build --locked -p nativane-cli --bin nativane` or set `NATIVANE_CLI` to the installed command. The UI test produces PNG captures in `.build/`. The app can show a saved component tree when an inspection-enabled native library and `ENTWURF_INSPECTOR` are available.

Linux live previews run in private namespaces with bounded runtime resources and an isolated X display. The selected Go toolchain and Nativane SDK are mounted for builds. The compiled design and runtime libraries are mounted for previews. Candidate Go source is a single `main.go` using the standard library and Nativane. The studio renders build snapshots in its canvas and opens live controls in a dedicated window. The Linux GTK path is the initial target.
