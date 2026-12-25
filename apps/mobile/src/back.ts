/** The part of the app plugin that the Android back button needs. */
export interface BackButton {
  addListener(event: 'backButton', listener: () => void): unknown;
  exitApp(): Promise<void>;
}

/** Back goes to the previous screen, and leaves the app when there is none. */
export function handleBack(phone: BackButton, app: { back(): boolean }): void {
  phone.addListener('backButton', () => {
    if (!app.back()) void phone.exitApp();
  });
}
