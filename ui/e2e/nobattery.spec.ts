import {expect, test} from '@playwright/test';

// A value no battery gives (STHD0001: 0.4 V with LOW_BAT, as some devices report while the
// battery is out or just back in): not "Batterie leer" - the status is unknown, the device page
// says no battery was measured, and the forecast does not call it low.

test('a reading no battery gives is not a low battery', async ({page, request}) => {
    const devs = (await (await request.get('api/v1/devices')).json()).devices as {address: string; no_battery?: boolean; voltage_low?: boolean; low_bat?: boolean}[];
    const sthd = devs.find((d) => d.address === 'STHD0001');
    expect(sthd?.low_bat).toBe(true);
    expect(sthd?.no_battery).toBe(true);
    expect(sthd?.voltage_low).toBeUndefined();
    const fc = (await (await request.get('api/v1/forecast')).json()).devices as {address: string; forecast: {state: string}}[];
    expect(fc.find((d) => d.address === 'STHD0001')?.forecast.state).not.toBe('low');

    await page.goto('./');
    await page.getByRole('button', {name: 'STHD0001', exact: true}).click();
    const detail = page.getByTestId('device-detail');
    await expect(detail).toBeVisible();
    await expect(detail.getByTestId('no-battery')).toHaveText('(keine Batterie gemessen)');
    await expect(detail.locator('.bat-pill.unknown')).toHaveText('Unbekannt');
    await expect(detail.locator('.bat-pill.low')).toHaveCount(0);
});
