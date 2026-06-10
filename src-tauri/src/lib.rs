use std::net::TcpListener;
use std::path::PathBuf;
use std::process::{Child, Command};
use std::sync::Mutex;
use tauri::Manager;

struct GoServer(Mutex<Option<Child>>);

// Asks the OS for a free port, then immediately releases it so the Go server
// can bind it.  There is a small TOCTOU window, but in practice this is fine
// on a single-user machine.
fn find_free_port() -> u16 {
    let listener = TcpListener::bind("127.0.0.1:0").expect("bind to port 0");
    listener.local_addr().unwrap().port()
}

fn binary_path(app: &tauri::AppHandle) -> PathBuf {
    if cfg!(debug_assertions) {
        // Dev: binary lives in the repo root, built by `make build`.
        PathBuf::from(env!("CARGO_MANIFEST_DIR"))
            .parent()
            .unwrap()
            .join("video_manger")
    } else {
        app.path().resource_dir().unwrap().join("video_manger")
    }
}

fn wait_for_port(port: u16) -> Result<(), Box<dyn std::error::Error>> {
    use std::net::TcpStream;
    use std::time::{Duration, Instant};
    let deadline = Instant::now() + Duration::from_secs(15);
    loop {
        if TcpStream::connect(("127.0.0.1", port)).is_ok() {
            return Ok(());
        }
        if Instant::now() >= deadline {
            return Err(format!(
                "video_manger did not bind port {} within 15s — run `make build` first",
                port
            )
            .into());
        }
        std::thread::sleep(Duration::from_millis(250));
    }
}

#[cfg_attr(mobile, tauri::mobile_entry_point)]
pub fn run() {
    let http_port = find_free_port();
    let https_port = find_free_port();

    tauri::Builder::default()
        .manage(GoServer(Mutex::new(None)))
        .setup(move |app| {
            let bin = binary_path(app.handle());
            let db = match std::env::var("VIDEO_MANGER_DB") {
                Ok(p) => std::path::PathBuf::from(p),
                Err(_) => {
                    let db_dir = app.path().app_data_dir()?;
                    std::fs::create_dir_all(&db_dir)?;
                    db_dir.join("video_manger.db")
                }
            };

            let child = Command::new(&bin)
                .arg(format!("--http-port={http_port}"))
                .arg(format!("--https-port={https_port}"))
                .arg(format!("--db={}", db.display()))
                .stdin(std::process::Stdio::null())
                .spawn()
                .map_err(|e| format!("failed to start {:?}: {}", bin, e))?;

            *app.state::<GoServer>().0.lock().unwrap() = Some(child);

            wait_for_port(http_port)?;

            let url = tauri::WebviewUrl::External(
                url::Url::parse(&format!("http://localhost:{http_port}")).unwrap(),
            );

            tauri::WebviewWindowBuilder::new(app, "main", url)
                .title("Video Manger")
                .inner_size(1400.0, 900.0)
                .build()?;

            Ok(())
        })
        .build(tauri::generate_context!())
        .expect("error building tauri application")
        .run(|app_handle, event| {
            if let tauri::RunEvent::Exit = event {
                let state = app_handle.state::<GoServer>();
                if let Ok(mut guard) = state.0.lock() {
                    if let Some(mut child) = guard.take() {
                        let _ = child.kill();
                        let _ = child.wait();
                    }
                };
            }
        });
}
