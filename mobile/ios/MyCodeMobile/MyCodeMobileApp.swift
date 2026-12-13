import SwiftUI
import UIKit

@main
struct MyCodeMobileApp: App {
    @UIApplicationDelegateAdaptor(MyCodeAppDelegate.self) private var appDelegate
    @State private var store = MyCodeStore()

    var body: some Scene {
        WindowGroup {
            MyCodeRootContainer(store: store)
                .task {
                    appDelegate.notificationManager = store.notifications
                    await store.bootstrap()
                    #if DEBUG
                    applyDebugLaunchRoute()
                    #endif
                }
                .onOpenURL { url in
                    store.handleDeepLink(url)
                }
        }
    }

    #if DEBUG
    private func applyDebugLaunchRoute() {
        if let raw = ProcessInfo.processInfo.environment["MYCODE_DEBUG_URL"],
           let url = URL(string: raw) {
            store.handleDeepLink(url)
        }
    }
    #endif
}

private struct MyCodeRootContainer: View {
    @Bindable var store: MyCodeStore
    @Environment(\.colorScheme) private var systemScheme
    @Environment(\.scenePhase) private var scenePhase

    private var effectiveColorScheme: ColorScheme {
        switch store.themeMode {
        case .system: systemScheme
        case .light: .light
        case .dark: .dark
        }
    }

    var body: some View {
        RootTabView(store: store)
            .environment(\.mycodePalette, MyCodePalette(colorScheme: effectiveColorScheme))
            .environment(\.mycodeL10n, store.l10n)
            .preferredColorScheme(preferredScheme)
            .onChange(of: scenePhase) { _, phase in
                if phase == .active {
                    Task {
                        await store.handleSceneBecameActive()
                    }
                } else if phase == .background {
                    store.handleSceneDidEnterBackground()
                }
            }
    }

    private var preferredScheme: ColorScheme? {
        switch store.themeMode {
        case .system: nil
        case .light: .light
        case .dark: .dark
        }
    }
}

final class MyCodeAppDelegate: NSObject, UIApplicationDelegate {
    var notificationManager: MyCodeNotificationManager?

    func application(
        _ application: UIApplication,
        didFinishLaunchingWithOptions launchOptions: [UIApplication.LaunchOptionsKey: Any]? = nil
    ) -> Bool {
        true
    }

    func application(_ application: UIApplication, didRegisterForRemoteNotificationsWithDeviceToken deviceToken: Data) {
        Task { @MainActor in
            notificationManager?.didRegisterForRemoteNotifications(deviceToken: deviceToken)
        }
    }
}
