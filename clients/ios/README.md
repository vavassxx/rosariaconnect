# RosariaConnect iOS Client

Native SwiftUI iOS client (iOS 16+) powered by the pure-Go `pkg/mobile` XCFramework (`Mobile.xcframework`).

## Build Locally (macOS + Xcode)

```bash
# 1. Install gomobile and xcodegen (once)
go install golang.org/x/mobile/cmd/gomobile@latest
gomobile init
brew install xcodegen

# 2. Build Mobile.xcframework from Go
gomobile bind -target=ios -iosversion=16.0 -o ./clients/ios/Frameworks/Mobile.xcframework ./pkg/mobile

# 3. Generate Xcode project and open
cd clients/ios
xcodegen generate
open RosariaConnect.xcodeproj
```
