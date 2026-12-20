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
    exit_confirmed: AtomicBool,
    internal_token: String,
}

fn generate_internal_token() -> String {
    use std::io::Read;
    let mut bytes = [0u8; 24];
    let mut ok = false;
    #[cfg(unix)]
    {
        if let Ok(mut f) = std::fs::File::open("/dev/urandom") {
            if f.read_exact(&mut bytes).is_ok() {
                ok = true;
            }
        }
    }
    if !ok {
        let nanos = std::time::SystemTime::now()
            .duration_since(std::time::UNIX_EPOCH)
            .map(|d| d.as_nanos())
            .unwrap_or(0);
        let pid = std::process::id() as u128;
        let seed = nanos ^ (pid << 64);
        for (i, b) in bytes.iter_mut().enumerate() {
            *b = ((seed >> ((i % 16) * 8)) as u8).wrapping_add((i as u8).wrapping_mul(37));
        }
    }
    bytes.iter().map(|b| format!("{b:02x}")).collect()
}

fn default_data_dir() -> PathBuf {
    #[cfg(target_os = "windows")]
    let home = std::env::var_os("USERPROFILE").map(PathBuf::from);
    #[cfg(not(target_os = "windows"))]
    let home = std::env::var_os("HOME").map(PathBuf::from);
    home.unwrap_or_else(|| PathBuf::from(".")).join(".phantomrelay")
}

fn copy_startup_password_to_clipboard() {
    let pw_file = default_data_dir().join("ui_password.txt");
    match std::fs::read_to_string(&pw_file) {
        Ok(raw) => {
            let pw = raw.trim();
            if pw.is_empty() {
                return;
            }
            #[cfg(target_os = "macos")]
            {
                use std::io::Write;
                if let Ok(mut child) = Command::new("pbcopy").stdin(Stdio::piped()).spawn() {
                    if let Some(mut stdin) = child.stdin.take() {
                        let _ = stdin.write_all(pw.as_bytes());
                    }
                    let _ = child.wait();
                }
                let _ = Command::new("osascript")
                    .args(["-e", "display notification \"已复制控制台启动密码到剪贴板\" with title \"PhantomRelay\""])
                    .spawn();
            }
            #[cfg(target_os = "linux")]
            {
                use std::io::Write;
                if let Ok(mut child) = Command::new("xclip").args(["-selection", "clipboard"]).stdin(Stdio::piped()).spawn() {
                    if let Some(mut stdin) = child.stdin.take() {
                        let _ = stdin.write_all(pw.as_bytes());
                    }
                    let _ = child.wait();
                }
            }
            #[cfg(target_os = "windows")]
            {
                use std::io::Write;
                if let Ok(mut child) = Command::new("clip").stdin(Stdio::piped()).spawn() {
                    if let Some(mut stdin) = child.stdin.take() {
                        let _ = stdin.write_all(pw.as_bytes());
                    }
                    let _ = child.wait();
                }
            }
        }
        Err(_) => {
            #[cfg(target_os = "macos")]
            {
                let _ = Command::new("osascript")
                    .args([
                        "-e",
                        "display dialog \"当前已设为固定密码模式，数据目录下无随机启动密码文件。\\n\\n如忘记密码，可在终端执行：\\nphantomrelay --reset-ui-password\" with title \"PhantomRelay 控制台密码\" buttons {\"知道了\"} default button \"知道了\"",
                    ])
                    .spawn();
            }
        }
    }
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

fn query_running_cloud_nodes(internal_token: &str) -> usize {
    use std::io::{Read, Write};
    use std::net::TcpStream;
    use std::time::Duration;

    let Ok(addr) = SIDECAR_UI_ADDR.parse() else {
        return 0;
    };
    let Ok(mut stream) = TcpStream::connect_timeout(&addr, Duration::from_millis(250)) else {
        return 0;
    };
    let _ = stream.set_read_timeout(Some(Duration::from_millis(400)));
    let _ = stream.set_write_timeout(Some(Duration::from_millis(250)));
    let req = format!(
        "GET /api/v1/snapshot HTTP/1.1\r\nHost: 127.0.0.1\r\nX-Internal-Token: {internal_token}\r\nConnection: close\r\n\r\n"
    );
    if stream.write_all(req.as_bytes()).is_err() {
        return 0;
    }
    let mut raw = String::new();
    let _ = stream.read_to_string(&mut raw);
    let Some((_, body)) = raw.split_once("\r\n\r\n") else {
        return 0;
    };
    let Ok(val) = serde_json::from_str::<serde_json::Value>(body) else {
        return 0;
    };
    let Some(nodes) = val.get("nodes").and_then(|v| v.as_array()) else {
        return 0;
    };
    nodes
        .iter()
        .filter(|n| {
            let prov = n.get("provider").and_then(|v| v.as_str()).unwrap_or("");
            let st = n.get("status").and_then(|v| v.as_str()).unwrap_or("");
            prov != "local-sim" && st != "destroyed" && st != "failed"
        })
        .count()
}

fn trigger_emergency_destroy_all(internal_token: &str) {
    use std::io::{Read, Write};
    use std::net::TcpStream;
    use std::time::Duration;

    let Ok(addr) = SIDECAR_UI_ADDR.parse() else {
        return;
    };
    let Ok(mut stream) = TcpStream::connect_timeout(&addr, Duration::from_millis(500)) else {
        return;
    };
    let _ = stream.set_read_timeout(Some(Duration::from_secs(25)));
    let _ = stream.set_write_timeout(Some(Duration::from_secs(2)));
    let req = format!(
        "POST /api/v1/pool/emergency-destroy HTTP/1.1\r\nHost: 127.0.0.1\r\nX-Internal-Token: {internal_token}\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
    );
    if stream.write_all(req.as_bytes()).is_ok() {
        let mut buf = [0u8; 512];
        let _ = stream.read(&mut buf);
    }
}

/// Returns true if app should proceed with exit, false to cancel exit.
fn confirm_exit_if_cloud_nodes_active(internal_token: &str) -> bool {
    let count = query_running_cloud_nodes(internal_token);
    if count == 0 {
        return true;
    }
    #[cfg(target_os = "macos")]
    {
        let script = format!(
            "button returned of (display dialog \"检测到仍有 {} 台云主机正在计费运行。\\n\\n是否先销毁全部云主机并释放 EIP 再退出 PhantomRelay？\" with title \"PhantomRelay 退出确认\" buttons {{\"取消\", \"仅退出\", \"销毁并退出\"}} default button \"销毁并退出\" cancel button \"取消\" with icon caution)",
            count
        );
        match Command::new("osascript").args(["-e", &script]).output() {
            Ok(out) if out.status.success() => {
                let choice = String::from_utf8_lossy(&out.stdout);
                if choice.contains("销毁并退出") {
                    trigger_emergency_destroy_all(internal_token);
                    return true;
                }
                if choice.contains("仅退出") {
                    return true;
                }
                return false;
            }
            _ => return false,
        }
    }
    #[cfg(not(target_os = "macos"))]
    {
        let _ = count;
        true
    }
}

fn request_graceful_http_shutdown(internal_token: &str) {
    use std::io::Write;
    use std::net::TcpStream;
    use std::time::Duration;
    if let Ok(mut stream) = TcpStream::connect_timeout(
        &SIDECAR_UI_ADDR.parse().unwrap(),
        Duration::from_millis(400),
    ) {
        let _ = stream.set_write_timeout(Some(Duration::from_millis(400)));
        let req = format!(
            "POST /api/v1/system/shutdown HTTP/1.1\r\nHost: 127.0.0.1\r\nX-Internal-Token: {internal_token}\r\nContent-Length: 0\r\nConnection: close\r\n\r\n"
        );
        let _ = stream.write_all(req.as_bytes());
        std::thread::sleep(Duration::from_millis(250));
    }
}

fn stop_sidecar_inner(state: &SidecarState) {
    // Ask running sidecar (including elevated root/Administrator TUN sidecars) to cleanly tear down TUN routes and exit
    request_graceful_http_shutdown(&state.internal_token);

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
    let data_dir = default_data_dir().to_string_lossy().to_string();
    let mut child = Command::new(&bin)
        .args(["--ui", SIDECAR_UI_ADDR, "--data", &data_dir, "--no-browser"])
        .env("PHANTOMRELAY_INTERNAL_TOKEN", &state.internal_token)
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
    let data_dir = default_data_dir().to_string_lossy().to_string();
    let internal_tok = state.internal_token.clone();
    stop_sidecar_inner(&state);

    #[cfg(target_os = "macos")]
    {
        let escaped_bin = bin_str.replace('\'', "'\\''");
        let escaped_data = data_dir.replace('\'', "'\\''");
        let escaped_tok = internal_tok.replace('\'', "'\\''");
        let shell_cmd = format!(
            "PHANTOMRELAY_INTERNAL_TOKEN='{escaped_tok}' nohup '{escaped_bin}' --ui {SIDECAR_UI_ADDR} --data '{escaped_data}' --no-browser --tun >/tmp/phantomrelay-tun.log 2>&1 &"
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
        let env_arg = format!("PHANTOMRELAY_INTERNAL_TOKEN={internal_tok}");
        let status = Command::new("pkexec")
            .args(["env", &env_arg, &bin_str, "--ui", SIDECAR_UI_ADDR, "--data", &data_dir, "--no-browser", "--tun"])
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
            "$env:PHANTOMRELAY_INTERNAL_TOKEN='{}'; Start-Process -FilePath '{}' -ArgumentList '--ui {SIDECAR_UI_ADDR} --data \"{}\" --no-browser --tun' -Verb RunAs -WindowStyle Hidden",
            internal_tok.replace('\'', "''"),
            bin_str.replace('\'', "''"),
            data_dir.replace('"', "`\"")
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
    let copy_pw_item = MenuItem::with_id(app, "copy_password", "复制启动密码", true, None::<&str>)?;
    let quit_item = MenuItem::with_id(app, "quit", "退出", true, None::<&str>)?;
    let menu = Menu::with_items(app, &[&show_item, &copy_pw_item, &quit_item])?;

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
            "copy_password" => {
                copy_startup_password_to_clipboard();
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
            exit_confirmed: AtomicBool::new(false),
            internal_token: generate_internal_token(),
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
        RunEvent::ExitRequested { api, .. } => {
            let state = app_handle.state::<SidecarState>();
            if !state.exit_confirmed.load(Ordering::SeqCst) {
                if confirm_exit_if_cloud_nodes_active(&state.internal_token) {
                    state.exit_confirmed.store(true, Ordering::SeqCst);
                } else {
                    api.prevent_exit();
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
