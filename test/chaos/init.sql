-- A synthetic ERP-like database for the chaos harness: invented vessels and
-- work orders, enough rows to hit the bridge's row cap.
IF DB_ID('chaosdb') IS NULL CREATE DATABASE chaosdb;
GO
USE chaosdb;
IF OBJECT_ID('dbo.vessels') IS NULL BEGIN
  CREATE TABLE dbo.vessels (ID int PRIMARY KEY, NAME nvarchar(50), IMO nvarchar(10));
  INSERT INTO dbo.vessels SELECT n, CONCAT(N'Vessel ', n), CONCAT('9', RIGHT('000000' + CAST(n AS varchar(6)), 6))
  FROM (SELECT TOP 50 ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS n FROM sys.all_objects) x;
END;
IF OBJECT_ID('dbo.work_orders') IS NULL BEGIN
  CREATE TABLE dbo.work_orders (ID int PRIMARY KEY, VESSEL int, STATUS int, DUE date, NOTES nvarchar(200));
  INSERT INTO dbo.work_orders
  SELECT n, 1 + n % 50, n % 4, DATEADD(day, n % 400, '2026-01-01'), CONCAT(N'Job ', n, N' · έλεγχος')
  FROM (SELECT TOP 200000 ROW_NUMBER() OVER (ORDER BY (SELECT NULL)) AS n FROM sys.all_objects a CROSS JOIN sys.all_objects b) x;
END;
IF SUSER_ID('askchief_chaos') IS NULL CREATE LOGIN askchief_chaos WITH PASSWORD = 'Chaos-Login-1!Aa', CHECK_POLICY = OFF;
IF USER_ID('askchief_chaos') IS NULL CREATE USER askchief_chaos FOR LOGIN askchief_chaos;
GRANT SELECT ON OBJECT::dbo.vessels TO askchief_chaos;
GRANT SELECT ON OBJECT::dbo.work_orders TO askchief_chaos;
GO
