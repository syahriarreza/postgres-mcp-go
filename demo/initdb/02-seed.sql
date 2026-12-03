-- Deterministic seed data for the demo store.

INSERT INTO customers (email, full_name, country, created_at) VALUES
    ('amelia.hart@example.com',     'Amelia Hart',      'GB', '2025-01-14 09:12:00+00'),
    ('budi.santoso@example.com',    'Budi Santoso',     'ID', '2025-02-03 03:45:00+00'),
    ('carlos.mendes@example.com',   'Carlos Mendes',    'BR', '2025-02-21 18:30:00+00'),
    ('diana.kowalski@example.com',  'Diana Kowalski',   'PL', '2025-03-08 11:05:00+00'),
    ('emeka.obi@example.com',       'Emeka Obi',        'NG', '2025-03-30 14:22:00+00'),
    ('fatima.zahra@example.com',    'Fatima Zahra',     'MA', '2025-04-17 08:40:00+00'),
    ('george.lin@example.com',      'George Lin',       'SG', '2025-05-02 02:15:00+00'),
    ('hannah.muller@example.com',   'Hannah Müller',    'DE', '2025-05-26 16:50:00+00'),
    ('isabel.garcia@example.com',   'Isabel García',    'ES', '2025-06-11 10:10:00+00'),
    ('james.okafor@example.com',    'James Okafor',     'US', '2025-07-04 21:35:00+00'),
    ('kenji.tanaka@example.com',    'Kenji Tanaka',     'JP', '2025-08-19 01:05:00+00'),
    ('lucia.rossi@example.com',     'Lucia Rossi',      'IT', '2025-09-23 13:55:00+00');

INSERT INTO products (sku, name, category, price, stock, discontinued) VALUES
    ('KB-MECH-87',   'Mechanical Keyboard TKL',        'Peripherals', 89.00, 42, false),
    ('MS-WL-PRO',    'Wireless Mouse Pro',             'Peripherals', 49.90, 120, false),
    ('MN-27-4K',     '27" 4K Monitor',                 'Displays',   329.00, 15, false),
    ('MN-24-FHD',    '24" Full HD Monitor',            'Displays',   149.00, 0,  true),
    ('HD-NC-300',    'Noise-Cancelling Headphones',    'Audio',      199.00, 33, false),
    ('SP-BT-MINI',   'Bluetooth Mini Speaker',         'Audio',       39.00, 75, false),
    ('CB-USBC-2M',   'USB-C Cable 2m',                 'Accessories', 12.50, 400, false),
    ('HB-USBC-7',    '7-in-1 USB-C Hub',               'Accessories', 54.00, 64, false),
    ('ST-LAP-ALU',   'Aluminium Laptop Stand',         'Accessories', 35.00, 88, false),
    ('WC-1080',      '1080p Webcam',                   'Peripherals', 69.00, 27, false),
    ('SSD-1TB-NV',   'NVMe SSD 1TB',                   'Storage',     79.00, 54, false),
    ('HDD-4TB-EXT',  'External HDD 4TB',               'Storage',    109.00, 19, false),
    ('CH-ERGO-01',   'Ergonomic Office Chair',         'Furniture',  289.00, 8,  false),
    ('DK-STAND-140', 'Standing Desk 140cm',            'Furniture',  459.00, 5,  false),
    ('LP-DESK-LED',  'LED Desk Lamp',                  'Furniture',   29.00, 0,  false);

INSERT INTO orders (customer_id, status, placed_at, shipped_at, note) VALUES
    (1,  'delivered', '2025-02-01 10:00:00+00', '2025-02-02 15:00:00+00', NULL),
    (2,  'delivered', '2025-02-15 04:30:00+00', '2025-02-17 09:00:00+00', 'Leave at the front desk'),
    (3,  'delivered', '2025-03-05 19:20:00+00', '2025-03-07 12:00:00+00', NULL),
    (1,  'delivered', '2025-03-28 08:45:00+00', '2025-03-29 10:30:00+00', NULL),
    (4,  'cancelled', '2025-04-02 12:10:00+00', NULL,                      'Customer changed their mind'),
    (5,  'delivered', '2025-04-20 15:00:00+00', '2025-04-23 08:00:00+00', NULL),
    (6,  'delivered', '2025-05-09 09:30:00+00', '2025-05-11 11:15:00+00', NULL),
    (7,  'delivered', '2025-06-01 03:00:00+00', '2025-06-02 07:45:00+00', 'Gift wrap please'),
    (2,  'delivered', '2025-06-18 05:15:00+00', '2025-06-20 10:00:00+00', NULL),
    (8,  'delivered', '2025-07-07 17:40:00+00', '2025-07-09 09:20:00+00', NULL),
    (9,  'shipped',   '2025-08-12 11:25:00+00', '2025-08-14 14:00:00+00', NULL),
    (10, 'delivered', '2025-08-30 22:10:00+00', '2025-09-02 16:30:00+00', NULL),
    (3,  'delivered', '2025-09-15 20:05:00+00', '2025-09-18 13:00:00+00', NULL),
    (11, 'shipped',   '2025-10-03 02:50:00+00', '2025-10-05 06:10:00+00', NULL),
    (12, 'paid',      '2025-10-21 14:35:00+00', NULL,                      NULL),
    (4,  'delivered', '2025-11-02 10:00:00+00', '2025-11-04 09:00:00+00', NULL),
    (5,  'paid',      '2025-11-14 16:20:00+00', NULL,                      'Deliver after 5pm'),
    (6,  'pending',   '2025-11-25 07:55:00+00', NULL,                      NULL),
    (8,  'pending',   '2025-11-28 18:15:00+00', NULL,                      NULL),
    (10, 'cancelled', '2025-11-29 23:40:00+00', NULL,                      'Duplicate order');

-- Line items reference products by SKU and copy the catalog price at purchase time.
INSERT INTO order_items (order_id, product_id, quantity, unit_price)
SELECT li.order_id, p.id, li.quantity, p.price
FROM (VALUES
    (1,  'KB-MECH-87', 1), (1,  'MS-WL-PRO',  1),
    (2,  'MN-27-4K',   1), (2,  'CB-USBC-2M', 2),
    (3,  'HD-NC-300',  1),
    (4,  'HB-USBC-7',  1), (4,  'ST-LAP-ALU', 1), (4, 'CB-USBC-2M', 3),
    (5,  'CH-ERGO-01', 1),
    (6,  'SSD-1TB-NV', 2), (6,  'HDD-4TB-EXT', 1),
    (7,  'SP-BT-MINI', 2),
    (8,  'WC-1080',    1), (8,  'MS-WL-PRO',  1), (8, 'KB-MECH-87', 1),
    (9,  'MN-24-FHD',  2),
    (10, 'DK-STAND-140', 1), (10, 'CH-ERGO-01', 1),
    (11, 'HD-NC-300',  1), (11, 'SP-BT-MINI', 1),
    (12, 'MN-27-4K',   2), (12, 'HB-USBC-7',  1),
    (13, 'SSD-1TB-NV', 1),
    (14, 'KB-MECH-87', 1), (14, 'WC-1080',    1),
    (15, 'ST-LAP-ALU', 2), (15, 'CB-USBC-2M', 4),
    (16, 'HDD-4TB-EXT', 1),
    (17, 'MN-27-4K',   1), (17, 'DK-STAND-140', 1),
    (18, 'SP-BT-MINI', 1),
    (19, 'HD-NC-300',  1), (19, 'MS-WL-PRO',  2),
    (20, 'SSD-1TB-NV', 3)
) AS li (order_id, sku, quantity)
JOIN products p ON p.sku = li.sku;

INSERT INTO internal.employee_salaries (employee_name, annual_salary) VALUES
    ('Store Manager',      72000.00),
    ('Warehouse Lead',     51000.00),
    ('Support Specialist', 43000.00);

-- Populate planner statistics so reltuples-based row estimates are accurate.
ANALYZE;
