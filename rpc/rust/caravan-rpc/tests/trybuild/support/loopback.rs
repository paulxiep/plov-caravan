//! A loopback server for the compile-pass cases that make a real call.

/// Mount the `#[wagon]` trait `T` (an interface this code declares, so it is
/// `Servable`), whose provider is registered, and serve its
/// wire routes on a loopback port from a background thread. Returns the base
/// address.
///
/// Call it first, before anything reads the settings: it turns the wire's
/// authentication off (`CARAVAN_RPC_AUTH=none`) for this process.
#[allow(dead_code)]
pub fn serve<T: ?Sized + caravan_rpc::Servable + 'static>() -> String {
    serve_mount(caravan_rpc::mount::Mount::new().interface::<T>())
}

/// [`serve`] for every wagon `mount` names.
#[allow(dead_code)]
pub fn serve_mount(mount: caravan_rpc::mount::Mount) -> String {
    // SAFETY: called before any other thread of this process starts.
    unsafe { std::env::set_var("CARAVAN_RPC_AUTH", "none") };
    let mounted = mount.build().expect("the serving checks pass");
    let listener = std::net::TcpListener::bind("127.0.0.1:0").expect("bind");
    let port = listener.local_addr().expect("address").port();
    listener.set_nonblocking(true).expect("non-blocking");
    std::thread::spawn(move || {
        let runtime = tokio::runtime::Builder::new_multi_thread()
            .enable_all()
            .build()
            .expect("runtime");
        runtime.block_on(async move {
            let listener = tokio::net::TcpListener::from_std(listener).expect("listener");
            axum::serve(listener, mounted.routes::<()>())
                .await
                .expect("serve");
        });
    });
    format!("http://127.0.0.1:{port}")
}
