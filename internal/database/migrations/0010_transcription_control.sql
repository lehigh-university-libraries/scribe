-- Deployment-wide emergency stop for model-driven transcription.
CREATE TABLE transcription_control (
  id TINYINT NOT NULL PRIMARY KEY,
  paused BOOLEAN NOT NULL DEFAULT FALSE,
  CHECK (id = 1)
) ENGINE=InnoDB;
INSERT INTO transcription_control (id, paused) VALUES (1, FALSE);
