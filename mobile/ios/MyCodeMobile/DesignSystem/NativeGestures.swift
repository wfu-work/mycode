import SwiftUI
import UIKit

/// Lightweight Taptic Engine feedback helper matching native iOS controls.
@MainActor
public enum MyCodeHaptics {
    public static func selection() {
        UISelectionFeedbackGenerator().selectionChanged()
    }

    public static func impact(_ style: UIImpactFeedbackGenerator.FeedbackStyle = .light) {
        UIImpactFeedbackGenerator(style: style).impactOccurred()
    }

    public static func notify(_ type: UINotificationFeedbackGenerator.FeedbackType) {
        UINotificationFeedbackGenerator().notificationOccurred(type)
    }
}

/// Restores UIKit's native left-edge interactive pop gesture when SwiftUI hides the
/// system navigation bar via `.toolbar(.hidden, for: .navigationBar)`.
///
/// Using a guarded delegate instead of setting `delegate = nil` prevents the well-known
/// UIKit freeze when swiping from the left edge on the root controller or mid-transition.
private struct NativePopGestureBridge: UIViewControllerRepresentable {
    func makeCoordinator() -> Coordinator {
        Coordinator()
    }

    func makeUIViewController(context: Context) -> BridgeViewController {
        let vc = BridgeViewController()
        vc.onAttach = { [weak coordinator = context.coordinator] nav in
            coordinator?.attach(to: nav)
        }
        return vc
    }

    func updateUIViewController(_ uiViewController: BridgeViewController, context: Context) {
        if let nav = uiViewController.resolvedNavigationController {
            context.coordinator.attach(to: nav)
        }
    }

    final class BridgeViewController: UIViewController {
        var onAttach: ((UINavigationController) -> Void)?

        var resolvedNavigationController: UINavigationController? {
            if let nav = navigationController { return nav }
            var current = parent
            while let vc = current {
                if let nav = vc.navigationController { return nav }
                current = vc.parent
            }
            return nil
        }

        override func viewWillAppear(_ animated: Bool) {
            super.viewWillAppear(animated)
            if let nav = resolvedNavigationController {
                onAttach?(nav)
            }
        }

        override func didMove(toParent parent: UIViewController?) {
            super.didMove(toParent: parent)
            if let nav = resolvedNavigationController {
                onAttach?(nav)
            }
        }
    }

    final class Coordinator: NSObject, UIGestureRecognizerDelegate {
        private weak var navigationController: UINavigationController?

        func attach(to nav: UINavigationController) {
            navigationController = nav
            nav.interactivePopGestureRecognizer?.isEnabled = true
            nav.interactivePopGestureRecognizer?.delegate = self
        }

        func gestureRecognizerShouldBegin(_ gestureRecognizer: UIGestureRecognizer) -> Bool {
            guard let nav = navigationController else { return false }
            return nav.viewControllers.count > 1 && nav.transitionCoordinator == nil
        }
    }
}

public extension View {
    func enableNativePopGesture() -> some View {
        background(
            NativePopGestureBridge()
                .frame(width: 0, height: 0)
                .allowsHitTesting(false)
        )
    }
}
