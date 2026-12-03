use std::path::PathBuf;
use std::process::{Child, Command, Stdio};
use std::sync::atomic::{AtomicBool, Ordering};
use std::sync::Mutex;

use serde::Serialize;
use tauri::{
    menu::{Menu, MenuItem},
    tray::{MouseButton, MouseButtonState, TrayIconBuilder, TrayIconEvent},
    AppHandle, Manager, RunEvent, State, WindowEvent,
};

const SIDECAR_UI_ADDR: &str = "127.0.0.1:18088";
const SIDECAR_GW_ADDR: &str = "127.0.0.1:1080";

struct SidecarState {
    child: Mutex<Option<Child>>,
    elevated: AtomicBool,
}

#[derive(Serialize)]
struct SidecarStatus {
    running: bool,
    elevated: bool,
    api_url: String,
    gateway_addr: String,
}

fn resolve_sidecar_binary() -> Result<PathBuf, String> {
    let exe = std::env::current_exe().map_err(|e| e.to_string())?;
    let exe_dir = exe.parent().ok_or("cannot resolve executable directory")?;

    // 1. Bundled Tauri externalBin location across macOS (arm64/x64), Linux (x64/arm64), Windows (x64/arm64)
    // Named `phantomrelay-core` so it never collides with `PhantomRelay` on case-insensitive macOS APFS / Windows NTFS.
    let ext = if cfg!(target_os = "windows") { ".exe" } else { "" };
    let candidates = [
        exe_dir.join(format!("phantomrelay-core{ext}")),
        exe_dir.join(format!("phantomrelay-core-aarch64-apple-darwin{ext}")),
        exe_dir.join(format!("phantomrelay-core-x86_64-apple-darwin{ext}")),
        exe_dir.join(format!("phantomrelay-core-x86_64-unknown-linux-gnu{ext}")),
        exe_dir.join(format!("phantomrelay-core-aarch64-unknown-linux-gnu{ext}")),
        exe_dir.join(format!("phantomrelay-core-x86_64-pc-windows-msvc{ext}")),
        exe_dir.join(format!("phantomrelay-core-aarch64-pc-windows-msvc{ext}")),
        // Dev fallback inside workspace
        PathBuf::from(env!("CARGO_MANIFEST_DIR"))
            .join("binaries")
            .join(format!("phantomrelay-core-aarch64-apple-darwin{ext}")),
        PathBuf::from(env!("CARGO_MANIFEST_DIR"))
            .join("binaries")
            .join(format!("phantomrelay-core-x86_64-apple-darwin{ext}")),
        PathBuf::from(env!("CARGO_MANIFEST_DIR"))
            .join("binaries")
            .join(format!("phantomrelay-core-x86_64-unknown-linux-gnu{ext}")),
        PathBuf::from(env!("CARGO_MANIFEST_DIR"))
            .join("binaries")
            .join(format!("phantomrelay-core-aarch64-unknown-linux-gnu{ext}")),
        PathBuf::from(env!("CARGO_MANIFEST_DIR"))
            .join("binaries")
            .join(format!("phantomrelay-core-x86_64-pc-windows-msvc{ext}")),
        PathBuf::from(env!("CARGO_MANIFEST_DIR"))
            .join("binaries")
            .join(format!("phantomrelay-core-aarch64-pc-windows-msvc{ext}")),
        PathBuf::from(env!("CARGO_MANIFEST_DIR"))
            .join("..")
            .join("bin")
            .join(format!("phantomrelay{ext}")),
    ];

    for c in candidates {
        if c.exists() {
            return Ok(c);
        }
    }
    Err("未找到 phantomrelay Go 核心引擎二进制，请先执行 `make tauri-sidecar`".into())
}

fn request_graceful_http_shutdown() {
    use std::io::Write;
    use std::net::TcpStream;
    use std::time::Duration;
    if let Ok(mut stream) = TcpStream::connect_timeout(
        &SIDECAR_UI_ADDR.parse().unwrap(),
        Duration::from_millis(400),
    ) {
        let _ = stream.set_write_timeout(Some(Duration::from_millis(400)));
        let _ = stream.write_all(
            b"POST /api/v1/system/shutdown HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: 0\r\nConnection: close\r\n\r\n",
        );
        std::thread::sleep(Duration::from_millis(250));
    }
}

fn stop_sidecar_inner(state: &SidecarState) {
    // Ask running sidecar (including elevated root/Administrator TUN sidecars) to cleanly tear down TUN routes and exit
    request_graceful_http_shutdown();

    if let Ok(mut guard) = state.child.lock() {
        if let Some(mut child) = guard.take() {
            let _ = child.kill();
            let _ = child.wait();
        }
    }
    state.elevated.store(false, Ordering::SeqCst);
}

fn wait_sidecar_ready(child: &mut Child) {
    use std::net::{SocketAddr, TcpStream};
    use std::time::{Duration, Instant};

    let Ok(addr) = SIDECAR_UI_ADDR.parse::<SocketAddr>() else {
        return;
    };
    let deadline = Instant::now() + Duration::from_secs(5);
    while Instant::now() < deadline {
        if TcpStream::connect_timeout(&addr, Duration::from_millis(80)).is_ok() {
            return;
        }
        if let Ok(Some(_)) = child.try_wait() {
            return;
        }
        std::thread::sleep(Duration::from_millis(50));
    }
}

fn spawn_normal_sidecar(state: &SidecarState) -> Result<(), String> {
    stop_sidecar_inner(state);
    let bin = resolve_sidecar_binary()?;
    let mut child = Command::new(&bin)
        .args(["--ui", SIDECAR_UI_ADDR, "--no-browser"])
        .stdout(Stdio::null())
        .stderr(Stdio::null())
        .spawn()
        .map_err(|e| format!("启动 phantomrelay sidecar 失败 ({}): {e}", bin.display()))?;

    wait_sidecar_ready(&mut child);

    if let Ok(mut guard) = state.child.lock() {
        *guard = Some(child);
    }
    state.elevated.store(false, Ordering::SeqCst);
    Ok(())
}

#[tauri::command]
fn set_window_title(app: AppHandle, title: String) -> Result<(), String> {
    let win = app
        .get_webview_window("main")
        .ok_or_else(|| "主窗口不存在".to_string())?;
    win.set_title(&title).map_err(|e| e.to_string())
}

#[tauri::command]
fn set_window_theme(app: AppHandle, theme: Option<String>) -> Result<String, String> {
    let win = app
        .get_webview_window("main")
        .ok_or_else(|| "主窗口不存在".to_string())?;
    let target = match theme.as_deref() {
        Some("dark") => Some(tauri::Theme::Dark),
        Some("light") => Some(tauri::Theme::Light),
        _ => None,
    };
    win.set_theme(target).map_err(|e| e.to_string())?;
    let resolved = match win.theme() {
        Ok(tauri::Theme::Dark) => "dark",
        _ => "light",
    };
    Ok(resolved.to_string())
}

#[tauri::command]
fn get_sidecar_status(state: State<'_, SidecarState>) -> SidecarStatus {
    let running = state
        .child
        .lock()
        .map(|g| g.is_some())
        .unwrap_or(false)
        || state.elevated.load(Ordering::SeqCst);
    SidecarStatus {
        running,
        elevated: state.elevated.load(Ordering::SeqCst),
        api_url: format!("http://{SIDECAR_UI_ADDR}"),
        gateway_addr: SIDECAR_GW_ADDR.to_string(),
    }
}

#[tauri::command]
fn restart_sidecar_elevated(state: State<'_, SidecarState>) -> Result<SidecarStatus, String> {
    let bin = resolve_sidecar_binary()?;
    let bin_str = bin.to_string_lossy().to_string();
    stop_sidecar_inner(&state);

    #[cfg(target_os = "macos")]
    {
        let escaped = bin_str.replace('\'', "'\\''");
        let shell_cmd = format!(
            "nohup '{escaped}' --ui {SIDECAR_UI_ADDR} --no-browser --tun >/tmp/phantomrelay-tun.log 2>&1 &"
        );
        let script = format!(
            "do shell script \"{}\" with administrator privileges",
            shell_cmd.replace('"', "\\\"")
        );
        let status = Command::new("osascript")
            .args(["-e", &script])
            .status()
            .map_err(|e| format!("调用 macOS 提权弹窗失败: {e}"))?;
        if !status.success() {
            let _ = spawn_normal_sidecar(&state);
            return Err("用户取消了管理员授权或提权失败".into());
        }
    }

    #[cfg(target_os = "linux")]
    {
        let status = Command::new("pkexec")
            .args([&bin_str, "--ui", SIDECAR_UI_ADDR, "--no-browser", "--tun"])
            .stdout(Stdio::null())
            .stderr(Stdio::null())
            .spawn();
        if let Err(e) = status {
            let _ = spawn_normal_sidecar(&state);
            return Err(format!("pkexec 提权失败: {e}"));
        }
    }

    #[cfg(target_os = "windows")]
    {
        let ps_args = format!(
            "Start-Process -FilePath '{}' -ArgumentList '--ui {SIDECAR_UI_ADDR} --no-browser --tun' -Verb RunAs -WindowStyle Hidden",
            bin_str.replace('\'', "''")
        );
        let status = Command::new("powershell")
            .args(["-NoProfile", "-Command", &ps_args])
            .status()
            .map_err(|e| format!("Windows UAC 提权失败: {e}"))?;
        if !status.success() {
            let _ = spawn_normal_sidecar(&state);
            return Err("用户取消了 UAC 管理员授权".into());
        }
    }

    state.elevated.store(true, Ordering::SeqCst);
    Ok(SidecarStatus {
        running: true,
        elevated: true,
        api_url: format!("http://{SIDECAR_UI_ADDR}"),
        gateway_addr: SIDECAR_GW_ADDR.to_string(),
    })
}

fn setup_tray(app: &AppHandle) -> tauri::Result<()> {
    let show_item = MenuItem::with_id(app, "show", "显示主窗口", true, None::<&str>)?;
    let quit_item = MenuItem::with_id(app, "quit", "退出", true, None::<&str>)?;
    let menu = Menu::with_items(app, &[&show_item, &quit_item])?;

    let mut builder = TrayIconBuilder::new()
        .menu(&menu)
        .show_menu_on_left_click(false)
        .tooltip("PhantomRelay — 多云弹性代理池 & TUN")
        .on_tray_icon_event(|tray, event| {
            if let TrayIconEvent::Click {
                button: MouseButton::Left,
                button_state: MouseButtonState::Up,
                ..
            } = event
            {
                let app = tray.app_handle();
                if let Some(win) = app.get_webview_window("main") {
                    let _ = win.unminimize();
                    let _ = win.show();
                    let _ = win.set_focus();
                }
            }
        })
        .on_menu_event(|app, event| match event.id.as_ref() {
            "show" => {
                if let Some(win) = app.get_webview_window("main") {
                    let _ = win.unminimize();
                    let _ = win.show();
                    let _ = win.set_focus();
                }
            }
            "quit" => {
                app.exit(0);
            }
            _ => {}
        });

    let tray_icon = tauri::include_image!("icons/tray-template.png");
    builder = builder.icon(tray_icon);
    #[cfg(target_os = "macos")]
    {
        builder = builder.icon_as_template(true);
    }
    let _ = builder.build(app)?;
    Ok(())
}

#[cfg_attr(mobile, tauri::mobile_entry_point)]
pub fn run() {
    let app = tauri::Builder::default()
        .manage(SidecarState {
            child: Mutex::new(None),
            elevated: AtomicBool::new(false),
        })
        .invoke_handler(tauri::generate_handler![
            get_sidecar_status,
            restart_sidecar_elevated,
            set_window_theme,
            set_window_title
        ])
        .on_window_event(|window, event| {
            // Clicking the window close button (top-left red button on macOS / X on Win/Linux)
            // hides the window to the tray/background instead of terminating the proxy engine.
            if let WindowEvent::CloseRequested { api, .. } = event {
                api.prevent_close();
                let _ = window.hide();
            }
        })
        .setup(|app| {
            let state = app.state::<SidecarState>();
            if let Err(err) = spawn_normal_sidecar(&state) {
                eprintln!("[PhantomRelay Tauri] warning: {err}");
            }
            let _ = setup_tray(app.handle());
            Ok(())
        })
        .build(tauri::generate_context!())
        .expect("error while building PhantomRelay Tauri application");

    app.run(|app_handle, event| match event {
        #[cfg(target_os = "macos")]
        RunEvent::Reopen {
            has_visible_windows,
            ..
        } => {
            if !has_visible_windows {
                if let Some(win) = app_handle.get_webview_window("main") {
                    let _ = win.unminimize();
                    let _ = win.show();
                    let _ = win.set_focus();
                }
            }
        }
        RunEvent::Exit => {
            let state = app_handle.state::<SidecarState>();
            stop_sidecar_inner(&state);
        }
        _ => {}
    });
}
