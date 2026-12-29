\getenv app_password CHIRYPTO_APP_DB_PASSWORD
\getenv market_password CHIRYPTO_MARKET_DB_PASSWORD
\getenv alert_password CHIRYPTO_ALERT_DB_PASSWORD

CREATE ROLE chirypto_app LOGIN PASSWORD :'app_password';
CREATE DATABASE app_db OWNER chirypto_app;

CREATE ROLE chirypto_market LOGIN PASSWORD :'market_password';
CREATE DATABASE market_db OWNER chirypto_market;

CREATE ROLE chirypto_alert LOGIN PASSWORD :'alert_password';
CREATE DATABASE alert_db OWNER chirypto_alert;

REVOKE CONNECT, TEMPORARY ON DATABASE app_db FROM PUBLIC;
REVOKE CONNECT, TEMPORARY ON DATABASE market_db FROM PUBLIC;
REVOKE CONNECT, TEMPORARY ON DATABASE alert_db FROM PUBLIC;

GRANT CONNECT ON DATABASE app_db TO chirypto_app;
GRANT CONNECT ON DATABASE market_db TO chirypto_market;
GRANT CONNECT ON DATABASE alert_db TO chirypto_alert;