import { test, expect, MOCK_SESSION } from './fixtures';

const GIB = 1024 ** 3;

test('sidebar footer shows machine usage, details on hover and toggles offline machines', async ({ mockedPage: page }) => {
  const now = Date.now();
  await page.route('/api/machines', (route) => route.fulfill({ json: [
    { key: 'local', remoteId: 'local', name: 'dries-mbp', local: true, online: true, stats: {
      timestamp: now, hostname: 'dries-mbp', os: 'macOS 26.1', uptimeSeconds: 3 * 86_400, cpuPercent: 12, cores: 12, load: [2.1, 2.4, 2.2],
      memoryUsed: 21.4 * GIB, memoryTotal: 36 * GIB, memoryAvailable: 14.6 * GIB, swapUsed: 0, swapTotal: 2 * GIB,
    } },
    { key: 'remote-1', remoteId: 'r-fractal', name: 'fractal', online: true, stats: {
      timestamp: now, hostname: 'fractal', os: 'arch', uptimeSeconds: 12 * 86_400, cpuPercent: 34, cores: 16, load: [5.42, 4.8, 4.11],
      memoryUsed: 13.1 * GIB, memoryTotal: 32 * GIB, memoryAvailable: 18.9 * GIB, swapUsed: 0.4 * GIB, swapTotal: 8 * GIB,
    } },
    { key: 'remote-2', remoteId: 'r-build', name: 'buildbox', online: true, stats: {
      timestamp: now, hostname: 'buildbox', cpuPercent: 93, memoryUsed: 55.8 * GIB, memoryTotal: 64 * GIB,
    } },
    { key: 'remote-3', remoteId: 'r-pi', name: 'pi-lab', online: false, lastSeen: now - 3 * 3_600_000 },
  ] }));
  await page.route('/api/resources?remoteId=r-fractal', (route) => route.fulfill({ json: {
    timestamp: now, cpuPercent: 0, memoryBytes: 0, processes: [], history: [],
  } }));
  await page.goto(`/session/${MOCK_SESSION.id}`);
  const machines = page.getByTestId('session-sidebar').getByRole('region', { name: 'Machines' });
  const fractal = machines.getByRole('button', { name: 'fractal: CPU 34%, memory 13.1 of 32.0 GB' });
  await expect(fractal).toContainText('34%');
  await expect(fractal).toContainText('13.1G');
  await expect(machines.getByRole('button', { name: /pi-lab/ })).toHaveCount(0);

  await fractal.hover();
  const card = page.getByRole('tooltip');
  await expect(card).toContainText('34% of 16 cores');
  await expect(card).toContainText('13.1 / 32.0 GB (41%)');
  if (process.env.SIDEBAR_MACHINES_SCREENSHOT) {
    await page.screenshot({ path: process.env.SIDEBAR_MACHINES_SCREENSHOT });
  }

  await machines.getByRole('button', { name: '+1 offline' }).click();
  await expect(machines.getByRole('button', { name: 'pi-lab: offline' })).toContainText('3h ago');
  // The choice is stored, so a reload keeps offline machines visible.
  await page.reload();
  await expect(machines.getByRole('button', { name: 'pi-lab: offline' })).toBeVisible();
  await fractal.focus();
  await fractal.press('Enter');
  await expect(page.getByRole('dialog', { name: 'Activity' })).toBeVisible();
  await expect(page.getByRole('tab', { name: 'Resources' })).toHaveAttribute('aria-selected', 'true');
  await expect(page).toHaveURL(/resourceMachine=r-fractal/);
  await expect(page.getByText('No managed processes are running.')).toBeVisible();
  await page.getByRole('button', { name: 'Close activity' }).click();
  await expect(fractal).toBeFocused();
  await machines.getByRole('button', { name: 'Hide offline' }).click();
  await expect(machines.getByRole('button', { name: /pi-lab/ })).toHaveCount(0);
});
