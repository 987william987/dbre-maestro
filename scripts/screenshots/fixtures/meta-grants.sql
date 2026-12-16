-- The platform validates MySQL DDL on a throwaway shadow schema it creates on its own metadata server;
-- these are the grants docs/reference/configuration.md asks for.
GRANT SELECT, INSERT, UPDATE, DELETE, CREATE, DROP, REFERENCES, ALTER ON `shadow\_%`.* TO 'maestro_app'@'%';
GRANT PROCESS ON *.* TO 'maestro_app'@'%';
