//! Synchronous C ABI. The host borrows packet bytes until the adapter returns.
//! Native state never stores any host pointer or request body.
mod admission;
mod execution;
mod journal;
mod route;

use admission::Gateway;
use std::{
    ffi::{c_char, CStr},
    os::unix::ffi::OsStrExt,
    path::Path,
    ptr, slice,
};

#[cfg(feature = "jemalloc")]
#[global_allocator]
static ALLOCATOR: tikv_jemallocator::Jemalloc = tikv_jemallocator::Jemalloc;

// An idle Relay must reclaim completed requests without another allocation
// or a periodic worker. The prefixed symbol does not affect libc.
#[cfg(feature = "jemalloc")]
#[no_mangle]
pub static _rjem_malloc_conf: &u8 = &b"dirty_decay_ms:0,muzzy_decay_ms:0,narenas:4\0"[0];

#[no_mangle]
pub extern "C" fn relay_allocator() -> *const c_char {
    #[cfg(feature = "jemalloc")]
    {
        let mut version: *const c_char = ptr::null();
        let mut len = std::mem::size_of_val(&version);
        // SAFETY: mallctl returns its own process-lifetime C string.
        let rc = unsafe {
            tikv_jemalloc_sys::mallctl(
                c"version".as_ptr(),
                ptr::addr_of_mut!(version).cast(),
                &mut len,
                ptr::null_mut(),
                0,
            )
        };
        if rc != 0 {
            return ptr::null();
        }
        version
    }
    #[cfg(not(feature = "jemalloc"))]
    {
        c"system".as_ptr()
    }
}

#[no_mangle]
pub extern "C" fn relay_buffer(size: usize) -> *mut u8 {
    if size == 0 {
        return ptr::null_mut();
    }
    let mut v = Vec::new();
    if v.try_reserve_exact(size).is_err() {
        return ptr::null_mut();
    }
    v.resize(size, 0u8);
    Box::into_raw(v.into_boxed_slice()).cast()
}

/// # Safety
/// Pointer and length must describe one live buffer returned by relay_buffer.
#[no_mangle]
pub unsafe extern "C" fn relay_free(p: *mut u8, n: usize) {
    if !p.is_null() {
        drop(Box::from_raw(ptr::slice_from_raw_parts_mut(p, n)))
    }
}

#[no_mangle]
pub extern "C" fn relay_open() -> *mut Gateway {
    Box::into_raw(Box::new(Gateway::default()))
}

/// # Safety
/// Called once after the host has released its last reference.
#[no_mangle]
pub unsafe extern "C" fn relay_close(g: *mut Gateway) {
    drop(Box::from_raw(g))
}

/// # Safety
/// Caller keeps the gateway alive throughout the call.
#[no_mangle]
pub unsafe extern "C" fn relay_wait(g: *const Gateway) -> u64 {
    (*g).wait()
}

/// # Safety
/// Host provides a live gateway, NUL-terminated op, and writable plan bytes
/// of length cap. Input and output share that storage, only during this call.
#[no_mangle]
pub unsafe extern "C" fn relay_apply(
    g: *const Gateway,
    op: *const c_char,
    raw: *mut u8,
    n: usize,
    cap: usize,
    now: i64,
    deadline: i64,
) -> i32 {
    if n > cap || raw.is_null() || g.is_null() {
        return -400;
    }
    let Ok(op) = CStr::from_ptr(op).to_str() else {
        return -400;
    };
    let Ok(p) = serde_json::from_slice(slice::from_raw_parts(raw, n)) else {
        return -400;
    };
    match (*g).apply(op, p, now, deadline) {
        Ok(plan) => {
            let mut dst = &mut slice::from_raw_parts_mut(raw, cap)[..];
            if serde_json::to_writer(&mut dst, &plan).is_err() {
                return -503;
            }
            (cap - dst.len()) as i32
        }
        Err(status) => -status,
    }
}

/// # Safety
/// Host supplies a trusted NUL-terminated journal path and readable bytes.
#[no_mangle]
pub unsafe extern "C" fn relay_persist(
    path: *const c_char,
    data: *const u8,
    n: usize,
    first: bool,
) -> i32 {
    let path = Path::new(std::ffi::OsStr::from_bytes(CStr::from_ptr(path).to_bytes()));
    match journal::commit(path, slice::from_raw_parts(data, n), first) {
        Ok(()) => 0,
        Err(e) => e.raw_os_error().unwrap_or(5),
    }
}

/// # Safety
/// Both immutable inputs are borrowed only until the function returns.
#[no_mangle]
pub unsafe extern "C" fn relay_dispatch(
    protocol: *const u8,
    plen: usize,
    raw: *const u8,
    n: usize,
    limit: u64,
) -> usize {
    if protocol.is_null() || raw.is_null() {
        return 0;
    }
    let Ok(mode) = std::str::from_utf8(slice::from_raw_parts(protocol, plen)) else {
        return 0;
    };
    route::dispatch(mode, slice::from_raw_parts(raw, n), limit).unwrap_or_default()
}

#[cfg(all(test, feature = "jemalloc"))]
#[test]
fn idle_pages_are_purged_immediately() {
    for name in [c"opt.dirty_decay_ms", c"opt.muzzy_decay_ms"] {
        let mut value: isize = -1;
        let mut len = std::mem::size_of_val(&value);
        let rc = unsafe {
            tikv_jemalloc_sys::mallctl(
                name.as_ptr(),
                ptr::addr_of_mut!(value).cast(),
                &mut len,
                ptr::null_mut(),
                0,
            )
        };
        assert_eq!(rc, 0);
        assert_eq!(value, 0);
    }
}

#[repr(C)]
pub struct Reply {
    data: *mut u8,
    size: usize,
    status: i32,
}

impl From<Result<Vec<u8>, i32>> for Reply {
    fn from(result: Result<Vec<u8>, i32>) -> Self {
        match result {
            Ok(data) => Self {
                size: data.len(),
                data: Box::into_raw(data.into_boxed_slice()).cast(),
                status: 200,
            },
            Err(status) => Self {
                size: 0,
                data: ptr::null_mut(),
                status,
            },
        }
    }
}

/// # Safety
/// The handle, journal path and request descriptor are borrowed for this
/// call. The caller must release a successful result with relay_free.
#[no_mangle]
pub unsafe extern "C" fn relay_execution(
    g: *const Gateway,
    path: *const c_char,
    data: *const u8,
    n: usize,
    now: i64,
    finish: bool,
) -> Reply {
    let path = Path::new(std::ffi::OsStr::from_bytes(CStr::from_ptr(path).to_bytes()));
    let raw = slice::from_raw_parts(data, n);
    let result = if finish {
        serde_json::from_slice(raw)
            .map_err(|_| 400)
            .and_then(|record| execution::finish(path, record))
    } else {
        serde_json::from_slice(raw)
            .map_err(|_| 400)
            .and_then(|start| (*g).begin(path, start, now))
    };
    result
        .and_then(|value| serde_json::to_vec(&value).map_err(|_| 503))
        .into()
}

/// # Safety
/// The control bytes are borrowed for this call. The caller releases the
/// returned prefix with relay_free.
#[no_mangle]
pub unsafe extern "C" fn relay_prefix(control: *const u8, n: usize, size: usize) -> Reply {
    let metadata = if n == 0 {
        &[]
    } else {
        slice::from_raw_parts(control, n)
    };
    execution::prefix(metadata, size).into()
}
