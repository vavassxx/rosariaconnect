//! Official Rust SDK for the RosariaConnect Core API (v1).
//! Zero external crate dependencies; communicates over HTTP/1.1 JSON-RPC 2.0.

use std::io::{Read, Write};
use std::net::{TcpStream, ToSocketAddrs};
use std::time::Duration;

const MAX_RESPONSE_BYTES: u64 = 8 * 1024 * 1024;

#[derive(Debug)]
pub enum SdkError {
    Io(std::io::Error),
    Http(String),
    Rpc(String),
}

impl From<std::io::Error> for SdkError {
    fn from(e: std::io::Error) -> Self {
        SdkError::Io(e)
    }
}

/// Client for the RosariaConnect Core API (v1).
pub struct Client {
    host_port: String,
    auth_token: Option<String>,
    timeout: Duration,
}

impl Client {
    pub fn new(host_port: impl Into<String>, auth_token: Option<String>) -> Self {
        Self {
            host_port: host_port.into(),
            auth_token,
            timeout: Duration::from_secs(15),
        }
    }

    pub fn call_raw(&self, method: &str, params_json: Option<&str>) -> Result<String, SdkError> {
        if self.host_port.bytes().any(|b| b == b'\r' || b == b'\n' || b < 0x20) {
            return Err(SdkError::Http("invalid host_port header characters".to_string()));
        }
        if let Some(t) = &self.auth_token {
            if t.bytes().any(|b| b == b'\r' || b == b'\n' || b < 0x20) {
                return Err(SdkError::Http("invalid auth_token header characters".to_string()));
            }
        }
        if method.is_empty() || !method.bytes().all(|b| b.is_ascii_alphanumeric() || b == b'_') {
            return Err(SdkError::Rpc("invalid RPC method name".to_string()));
        }
        let params = params_json.unwrap_or("null");
        let body = format!(
            r#"{{"jsonrpc":"2.0","id":1,"method":"{}","params":{}}}"#,
            method, params
        );

        let addr = self
            .host_port
            .to_socket_addrs()?
            .next()
            .ok_or_else(|| SdkError::Http("failed to resolve host_port".to_string()))?;
        let mut stream = TcpStream::connect_timeout(&addr, self.timeout)?;
        stream.set_read_timeout(Some(self.timeout))?;
        stream.set_write_timeout(Some(self.timeout))?;

        let auth_header = match &self.auth_token {
            Some(t) if !t.is_empty() => format!("Authorization: Bearer {}\r\n", t),
            _ => String::new(),
        };
        let req = format!(
            "POST /v1/rpc HTTP/1.1\r\nHost: {}\r\nContent-Type: application/json\r\nContent-Length: {}\r\n{}Connection: close\r\n\r\n{}",
            self.host_port,
            body.len(),
            auth_header,
            body
        );
        stream.write_all(req.as_bytes())?;

        let mut resp = String::new();
        stream.take(MAX_RESPONSE_BYTES).read_to_string(&mut resp)?;
        let (head, payload) = resp
            .split_once("\r\n\r\n")
            .ok_or_else(|| SdkError::Http("malformed HTTP response".to_string()))?;
        if !head.starts_with("HTTP/1.1 200") && !head.starts_with("HTTP/1.0 200") {
            return Err(SdkError::Http(head.lines().next().unwrap_or("").to_string()));
        }
        if payload.contains(r#""error":{"#) {
            return Err(SdkError::Rpc(payload.to_string()));
        }
        Ok(payload.to_string())
    }

    pub fn get_network_info(&self) -> Result<String, SdkError> {
        self.call_raw("GetNetworkInfo", None)
    }

    pub fn estimate_fee(&self, target_weight: u64) -> Result<String, SdkError> {
        let params = format!(r#"{{"target_weight":{}}}"#, target_weight);
        self.call_raw("EstimateFee", Some(&params))
    }

    pub fn submit_transaction(&self, tx_hex: &str) -> Result<String, SdkError> {
        if tx_hex.is_empty() || tx_hex.len() % 2 != 0 || !tx_hex.bytes().all(|b| b.is_ascii_hexdigit()) {
            return Err(SdkError::Rpc("tx_hex must be valid even-length hex".to_string()));
        }
        let params = format!(r#"{{"tx_hex":"{}"}}"#, tx_hex);
        self.call_raw("SubmitTransaction", Some(&params))
    }
}

#[cfg(test)]
mod tests {
    use super::*;
    use std::net::TcpListener;
    use std::thread;

    #[test]
    fn test_rust_sdk_json_rpc_request_and_auth() {
        let listener = TcpListener::bind("127.0.0.1:0").unwrap();
        let addr = listener.local_addr().unwrap().to_string();

        thread::spawn(move || {
            let (mut conn, _) = listener.accept().unwrap();
            let mut buf = [0u8; 1024];
            let n = conn.read(&mut buf).unwrap();
            let req = String::from_utf8_lossy(&buf[..n]);
            assert!(req.contains("POST /v1/rpc HTTP/1.1"));
            assert!(req.contains("Authorization: Bearer secret-token"));
            assert!(req.contains(r#""method":"GetNetworkInfo""#));

            let body = r#"{"jsonrpc":"2.0","id":1,"result":{"api_version":"v1","network_id":3}}"#;
            let resp = format!(
                "HTTP/1.1 200 OK\r\nContent-Type: application/json\r\nContent-Length: {}\r\nConnection: close\r\n\r\n{}",
                body.len(),
                body
            );
            conn.write_all(resp.as_bytes()).unwrap();
        });

        let client = Client::new(addr, Some("secret-token".to_string()));
        let res = client.get_network_info().unwrap();
        assert!(res.contains(r#""api_version":"v1""#));
    }
}
